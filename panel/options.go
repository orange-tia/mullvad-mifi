package main

// Extra tunnel options exposed to the UI: DAITA, quantum resistance, multihop (+ entry
// location), obfuscation, IPv6 and WireGuard MTU. Read from GetSettings, written with the
// dedicated RPCs. (The daemon's JSON patch RPC only permits relay IP overrides.)

import (
	"context"
	"strconv"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"wgpanel/mvpb"
)

type Options struct {
	Daita       bool   `json:"daita"`
	Quantum     string `json:"quantum"`     // auto|on|off
	Multihop    string `json:"multihop"`    // auto|on|off
	Entry       Loc    `json:"entry"`       // multihop entry location
	Obfuscation string `json:"obfuscation"` // auto|off|wireguard_port|udp2tcp|shadowsocks
	Ipv6        bool   `json:"ipv6"`
	Mtu         uint32 `json:"mtu"` // 0 = auto
}

var obfNames = map[mvpb.ObfuscationSettings_SelectedObfuscation]string{
	mvpb.ObfuscationSettings_AUTO:           "auto",
	mvpb.ObfuscationSettings_OFF:            "off",
	mvpb.ObfuscationSettings_WIREGUARD_PORT: "wireguard_port",
	mvpb.ObfuscationSettings_UDP2TCP:        "udp2tcp",
	mvpb.ObfuscationSettings_SHADOWSOCKS:    "shadowsocks",
	mvpb.ObfuscationSettings_QUIC:           "quic",
	mvpb.ObfuscationSettings_LWO:            "lwo",
}

func multihopName(m mvpb.WireguardConstraints_Multihop) string {
	switch m {
	case mvpb.WireguardConstraints_Always:
		return "on"
	case mvpb.WireguardConstraints_Never:
		return "off"
	}
	return "auto"
}

func optionsFrom(s *mvpb.Settings) Options {
	o := Options{}
	to := s.GetTunnelOptions()
	o.Daita = to.GetDaita().GetEnabled()
	switch {
	case to.QuantumResistant == nil:
		o.Quantum = "auto"
	case to.GetQuantumResistant().GetState() == mvpb.QuantumResistantState_ON:
		o.Quantum = "on"
	default:
		o.Quantum = "off"
	}
	o.Ipv6 = to.GetEnableIpv6()
	if m := to.GetMtu(); m != 0 && m <= 65535 {
		o.Mtu = m
	}
	wc := s.GetRelaySettings().GetNormal().GetWireguardConstraints()
	o.Multihop = multihopName(wc.GetMultihop())
	o.Entry = geoLoc(wc.GetEntryLocation().GetLocation())
	o.Obfuscation = obfNames[s.GetObfuscationSettings().GetSelectedObfuscation()]
	if o.Obfuscation == "" {
		o.Obfuscation = "auto"
	}
	return o
}

func rpcOptions() (Options, error) {
	var o Options
	err := rpcSimple(func(ctx context.Context, c mvpb.ManagementServiceClient) error {
		s, err := c.GetSettings(ctx, &emptypb.Empty{})
		if err != nil {
			return err
		}
		o = optionsFrom(s)
		return nil
	})
	return o, err
}

func truthy(v string) bool {
	switch v {
	case "true", "1", "on":
		return true
	}
	return false
}

var onOff = map[string]bool{"on": true, "off": true}

// rpcSetOption applies one option. Values arrive as strings from the API.
func rpcSetOption(key, val string) error {
	val = strings.ToLower(strings.TrimSpace(val))
	return rpcSimple(func(ctx context.Context, c mvpb.ManagementServiceClient) error {
		switch key {
		case "daita":
			_, err := c.SetEnableDaita(ctx, wrapperspb.Bool(truthy(val)))
			return err
		case "ipv6":
			_, err := c.SetEnableIpv6(ctx, wrapperspb.Bool(truthy(val)))
			return err
		case "quantum":
			if !onOff[val] {
				return errBadValue("quantum must be on or off")
			}
			state := mvpb.QuantumResistantState_OFF
			if val == "on" {
				state = mvpb.QuantumResistantState_ON
			}
			_, err := c.SetQuantumResistantTunnel(ctx, &mvpb.QuantumResistantState{State: state})
			return err
		case "mtu":
			n, err := strconv.ParseUint(val, 10, 32)
			if err != nil || (n != 0 && (n < 576 || n > 1420)) {
				return errBadValue("mtu must be 0 (auto) or 576-1420")
			}
			_, err = c.SetWireguardMtu(ctx, wrapperspb.UInt32(uint32(n)))
			return err
		case "obfuscation":
			var sel mvpb.ObfuscationSettings_SelectedObfuscation
			for k, name := range obfNames {
				if name == val {
					sel = k
				}
			}
			if sel == mvpb.ObfuscationSettings_AUTO && val != "auto" {
				return errBadValue("unknown obfuscation mode")
			}
			// keep the mode-specific sub-settings (ports) that are already configured
			cur, err := c.GetSettings(ctx, &emptypb.Empty{})
			if err != nil {
				return err
			}
			ob := proto.Clone(cur.GetObfuscationSettings()).(*mvpb.ObfuscationSettings)
			ob.SelectedObfuscation = sel
			_, err = c.SetObfuscationSettings(ctx, ob)
			return err
		case "multihop", "entry_country":
			s, err := c.GetSettings(ctx, &emptypb.Empty{})
			if err != nil {
				return err
			}
			n := s.GetRelaySettings().GetNormal()
			if n == nil {
				return errBadValue("not in normal relay mode")
			}
			n = proto.Clone(n).(*mvpb.NormalRelaySettings)
			wc := n.GetWireguardConstraints()
			if wc == nil {
				wc = &mvpb.WireguardConstraints{}
				n.WireguardConstraints = wc
			}
			switch key {
			case "multihop":
				if !onOff[val] && val != "auto" {
					return errBadValue("multihop must be auto, on or off")
				}
				wc.Multihop = mvpb.WireguardConstraints_Auto
				if val == "on" {
					wc.Multihop = mvpb.WireguardConstraints_Always
				} else if val == "off" {
					wc.Multihop = mvpb.WireguardConstraints_Never
				}
			default: // entry country ("": automatic)
				wc.EntryLocation = nil
				if val != "" {
					if len(val) != 2 {
						return errBadValue("entry country must be a 2-letter code")
					}
					wc.EntryLocation = &mvpb.LocationConstraint{Type: &mvpb.LocationConstraint_Location{
						Location: &mvpb.GeographicLocationConstraint{Country: val},
					}}
				}
			}
			_, err = c.SetRelaySettings(ctx, &mvpb.RelaySettings{Endpoint: &mvpb.RelaySettings_Normal{Normal: n}})
			return err
		}
		return errBadValue("unknown option")
	})
}

func setOption(key, val string) (Options, error) {
	if err := rpcSetOption(key, val); err != nil {
		return Options{}, err
	}
	return rpcOptions()
}

type badValue string

func (e badValue) Error() string { return string(e) }

func errBadValue(msg string) error { return badValue(msg) }
