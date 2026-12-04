package main

// gRPC client for the official mullvad-daemon management interface. All reads and
// writes go through the daemon's typed RPC — no CLI output parsing.

import (
	"context"
	"sort"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"wgpanel/mvpb"
)

var rpcConn *grpc.ClientConn

func rpcDial() error {
	if rpcConn != nil {
		return nil
	}
	c, err := grpc.NewClient("unix://"+sockPath,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(16<<20)),
	)
	if err != nil {
		return err
	}
	rpcConn = c
	return nil
}

func rpcCall(f func(ctx context.Context, c mvpb.ManagementServiceClient) error, timeout time.Duration) error {
	if err := rpcDial(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	return f(ctx, mvpb.NewManagementServiceClient(rpcConn))
}

func rpcSimple(f func(ctx context.Context, c mvpb.ManagementServiceClient) error) error {
	return rpcCall(f, 10*time.Second)
}

// ---------- API-facing types ----------

type Loc struct {
	Country  string `json:"country"`
	City     string `json:"city"`
	Hostname string `json:"hostname"`
}

type Status struct {
	State       string `json:"state"` // uninstalled|daemon-down|disconnected|connecting|connected|disconnecting|error
	Lockdown    bool   `json:"lockdown"`
	AutoConnect bool   `json:"autoconnect"`
	Clients     bool   `json:"clients"`
	Daemon      bool   `json:"daemon"`
	Installed   bool   `json:"installed"`
	Account     string `json:"account"`
	LoggedIn    bool   `json:"loggedIn"`
	Expiry      string `json:"expiry"`
	Location    Loc    `json:"location"`
	Exit        Loc    `json:"exit"`
	ExitIP      string `json:"exitIp"`
	Server      Loc    `json:"server"` // relay actually in use while connected/connecting
	Endpoint    string `json:"endpoint"`
	Error       string `json:"error"`
	Version     string `json:"version"`
}

type Relay struct {
	Hostname string `json:"hostname"`
	IP       string `json:"ip"`
	Provider string `json:"provider"`
	Owned    bool   `json:"owned"`
	Active   bool   `json:"active"`
}
type City struct {
	Name   string  `json:"name"`
	Code   string  `json:"code"`
	Relays []Relay `json:"relays"`
}
type Country struct {
	Name   string `json:"name"`
	Code   string `json:"code"`
	Cities []City `json:"cities"`
}

func geoLoc(g *mvpb.GeographicLocationConstraint) Loc {
	if g == nil {
		return Loc{}
	}
	return Loc{Country: g.GetCountry(), City: g.GetCity(), Hostname: g.GetHostname()}
}

// ---------- reads ----------

func rpcStatus() Status {
	st := Status{State: "unknown", Version: version, Clients: clientsEnabled()}
	if !cliAvailable() {
		st.State = "uninstalled"
		return st
	}
	st.Installed = true
	err := rpcCall(func(ctx context.Context, c mvpb.ManagementServiceClient) error {
		ts, err := c.GetTunnelState(ctx, &emptypb.Empty{})
		if err != nil {
			return err
		}
		var g *mvpb.GeoIpLocation
		switch s := ts.GetState().(type) {
		case *mvpb.TunnelState_Disconnected_:
			st.State = "disconnected"
			if g := s.Disconnected.GetDisconnectedLocation(); g != nil {
				st.Exit = Loc{Country: g.GetCountry(), City: g.GetCity()}
				st.ExitIP = g.GetIpv4()
			}
		case *mvpb.TunnelState_Connecting_:
			st.State = "connecting"
			g = s.Connecting.GetRelayInfo().GetLocation()
			st.Location = geoLoc(g.GetLocation())
		case *mvpb.TunnelState_Connected_:
			st.State = "connected"
			g = s.Connected.GetRelayInfo().GetLocation()
			st.Endpoint = s.Connected.GetRelayInfo().GetTunnelEndpoint().GetAddress()
		case *mvpb.TunnelState_Disconnecting_:
			st.State = "disconnecting"
		case *mvpb.TunnelState_Error_:
			st.State = "error"
			st.Error = strings.ToLower(s.Error.GetErrorState().GetCause().String())
		}
		if g != nil { // exit GeoIpLocation; `location` = selected relay when connected
			st.Exit = Loc{Country: g.GetCountry(), City: g.GetCity()}
			st.ExitIP = g.GetIpv4()
			st.Server = geoLoc(g.GetLocation())
			st.Location = st.Server
		}
		set, err := c.GetSettings(ctx, &emptypb.Empty{})
		if err != nil {
			return err
		}
		st.Lockdown = lockdownOn() // daemon-side lockdown is unsupported on this build
		st.AutoConnect = set.GetAutoConnect()
		st.Location = geoLoc(set.GetRelaySettings().GetNormal().GetLocation().GetLocation())
		dev, err := c.GetDevice(ctx, &emptypb.Empty{})
		if err != nil {
			return err
		}
		st.LoggedIn = dev.GetState() == mvpb.DeviceState_LOGGED_IN
		if st.LoggedIn {
			st.Account = dev.GetDevice().GetAccountNumber()
			if ad, err := c.GetAccountData(ctx, wrapperspb.String(st.Account)); err == nil && ad.GetExpiry() != nil {
				st.Expiry = ad.GetExpiry().AsTime().Format("2006-01-02")
			}
		}
		return nil
	}, 4*time.Second)
	if err != nil {
		st.Daemon = daemonRunning()
		st.State = "daemon-down"
		if st.Daemon {
			st.State = "error"
			st.Error = "daemon not responding"
		}
		return st
	}
	st.Daemon = true
	return st
}

func rpcRelays() ([]Country, error) {
	var out []Country
	err := rpcCall(func(ctx context.Context, c mvpb.ManagementServiceClient) error {
		rl, err := c.GetRelayLocations(ctx, &emptypb.Empty{})
		if err != nil {
			return err
		}
		for _, co := range rl.GetCountries() {
			ct := Country{Name: co.GetName(), Code: co.GetCode()}
			for _, ci := range co.GetCities() {
				city := City{Name: ci.GetName(), Code: ci.GetCode()}
				for _, r := range ci.GetRelays() {
					if r.GetEndpointData() == nil {
						continue // not a WireGuard relay
					}
					city.Relays = append(city.Relays, Relay{
						Hostname: r.GetHostname(), IP: r.GetIpv4AddrIn(), Provider: r.GetProvider(),
						Owned: r.GetOwned(), Active: r.GetActive(),
					})
				}
				if len(city.Relays) > 0 {
					ct.Cities = append(ct.Cities, city)
				}
			}
			if len(ct.Cities) > 0 {
				out = append(out, ct)
			}
		}
		return nil
	}, 8*time.Second)
	sort.SliceStable(out, func(a, b int) bool { return strings.ToLower(out[a].Name) < strings.ToLower(out[b].Name) })
	for i := range out {
		cs := out[i].Cities
		sort.SliceStable(cs, func(a, b int) bool { return strings.ToLower(cs[a].Name) < strings.ToLower(cs[b].Name) })
	}
	return out, err
}

// ---------- writes ----------

func rpcConnectTunnel() error {
	return rpcSimple(func(ctx context.Context, c mvpb.ManagementServiceClient) error {
		_, e := c.ConnectTunnel(ctx, &emptypb.Empty{})
		return e
	})
}

func rpcDisconnect() error {
	return rpcSimple(func(ctx context.Context, c mvpb.ManagementServiceClient) error {
		_, e := c.DisconnectTunnel(ctx, &wrapperspb.StringValue{})
		return e
	})
}

// setRelay sets the exit location. The daemon requires a complete NormalRelaySettings
// (wireguard_constraints must be present), so the current constraints are kept and only
// the location is replaced.
func setRelay(l Loc) error {
	return rpcSimple(func(ctx context.Context, c mvpb.ManagementServiceClient) error {
		cur, err := c.GetSettings(ctx, &emptypb.Empty{})
		if err != nil {
			return err
		}
		n := cur.GetRelaySettings().GetNormal()
		if n == nil {
			n = &mvpb.NormalRelaySettings{}
		} else {
			n = proto.Clone(n).(*mvpb.NormalRelaySettings)
		}
		if n.WireguardConstraints == nil {
			n.WireguardConstraints = &mvpb.WireguardConstraints{}
		}
		n.Location = nil
		if l.Country != "" {
			g := &mvpb.GeographicLocationConstraint{Country: l.Country}
			if l.City != "" {
				g.City = &l.City
			}
			if l.Hostname != "" {
				g.Hostname = &l.Hostname
			}
			n.Location = &mvpb.LocationConstraint{Type: &mvpb.LocationConstraint_Location{Location: g}}
		}
		_, err = c.SetRelaySettings(ctx, &mvpb.RelaySettings{Endpoint: &mvpb.RelaySettings_Normal{Normal: n}})
		return err
	})
}

func rpcSetRelay(l Loc) error { return setRelay(l) }
func rpcSetRelayAny() error   { return setRelay(Loc{}) }

func rpcSetAutoConnect(on bool) error {
	return rpcSimple(func(ctx context.Context, c mvpb.ManagementServiceClient) error {
		_, e := c.SetAutoConnect(ctx, wrapperspb.Bool(on))
		return e
	})
}

// rpcLogin blocks until the daemon finished logging in (or timed out).
func rpcLogin(number string) error {
	return rpcCall(func(ctx context.Context, c mvpb.ManagementServiceClient) error {
		_, e := c.LoginAccount(ctx, wrapperspb.String(number))
		return e
	}, 120*time.Second)
}

func rpcLogout() error {
	return rpcSimple(func(ctx context.Context, c mvpb.ManagementServiceClient) error {
		_, e := c.LogoutAccount(ctx, wrapperspb.String(""))
		return e
	})
}
