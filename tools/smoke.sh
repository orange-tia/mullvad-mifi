#!/system/bin/sh
# Root smoke test: prints identity, TUN node and free space. Run via tools/device-root.sh
OUT=/data/local/tmp/root-out.txt
id > $OUT
ls -la /dev/net/tun >> $OUT 2>&1
df /data >> $OUT 2>&1
chmod 666 $OUT
