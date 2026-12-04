#!/usr/bin/env python3
"""Replace init.class_main.sh inside the boot.img ramdisk, rebuild the image.
newc alignment is relative to file start (GNU cpio)."""
import struct, gzip, sys

# usage: repack_boot.py <original boot.img> <ramdisk dir> <output boot.img>
#   ramdisk dir = unpacked cpio contents with the edited init.target.rc, which gains:
#       service wgpanel /data/mullvad/bin/wgpanel -action serve
#           class main
#           user root
#           group root net_admin net_raw
BOOT, RD, OUT = sys.argv[1], sys.argv[2], sys.argv[3]
TARGET = b'init.target.rc'
REPL = {b'init.target.rc': open(RD + '/init.target.rc', 'rb').read()}

raw = open(BOOT,'rb').read()
ksize, kaddr, rsize, raddr = struct.unpack('<4I', raw[8:24])
ssize, saddr = struct.unpack('<2I', raw[24:32])
tags, pagesize, dtsize = struct.unpack('<3I', raw[32:44])
print('kernel %d ramdisk %d second %d dt %d page %d' % (ksize, rsize, ssize, dtsize, pagesize))

def upad(n): return (n + pagesize - 1)//pagesize*pagesize
def a4(n): return (n + 3)//4*4

kstart = pagesize
rstart = kstart + upad(ksize)
sstart = rstart + upad(rsize)
dstart = sstart + upad(ssize)
ramdisk = gzip.decompress(raw[rstart:rstart+rsize])

out = bytearray()
pos = 0
replaced = False
tail_start = None
while pos + 110 <= len(ramdisk) and ramdisk[pos:pos+6] == b'070701':
    fields = [int(ramdisk[pos+6+i*8:pos+14+i*8],16) for i in range(13)]
    (ino, mode, uid, gid, nlink, mtime, fsz, dmaj, dmin, rmaj, rmin, namesz, chk) = fields
    name = ramdisk[pos+110:pos+110+namesz-1]
    data_off = a4(pos + 110 + namesz)
    data = ramdisk[data_off:data_off+fsz]
    next_pos = a4(data_off + fsz)
    if name in REPL:
        NEWFILE = REPL[name]
        newnamesz = len(name) + 1
        hdr = b'070701' + b''.join(b'%08X' % f for f in
            [ino, mode, uid, gid, nlink, mtime, len(NEWFILE), dmaj, dmin, rmaj, rmin, newnamesz, 0])
        out += hdr + name + b'\x00'
        out += b'\x00' * (a4(len(out)) - len(out))
        out += NEWFILE
        out += b'\x00' * (a4(len(out)) - len(out))
        replaced = True
        print('replaced %s: %d -> %d bytes' % (name.decode(), fsz, len(NEWFILE)))
    else:
        out += ramdisk[pos:next_pos]
    pos = next_pos
    if name == b'TRAILER!!!':
        tail_start = pos
        break
assert replaced, 'target not found in cpio'

if tail_start and tail_start < len(ramdisk):
    out += ramdisk[tail_start:]   # keep anything after the trailer verbatim
print('new cpio %d bytes (orig %d)' % (len(out), len(ramdisk)))

new_ramdisk = gzip.compress(bytes(out), 6)
print('new ramdisk gz %d (orig %d)' % (len(new_ramdisk), rsize))

img = bytearray()
img += raw[0:pagesize]
img += raw[kstart:kstart+upad(ksize)]
img += new_ramdisk
while len(img) % pagesize: img += b'\x00'
if ssize:  img += raw[sstart:sstart+upad(ssize)]
if dtsize: img += raw[dstart:dstart+upad(dtsize)]
struct.pack_into('<I', img, 16, len(new_ramdisk))
open(OUT,'wb').write(bytes(img))
print('wrote %s: %d bytes' % (OUT, len(img)))

# verify
chk = open(OUT,'rb').read()
rsz = struct.unpack('<I', chk[16:20])[0]
d2 = gzip.decompress(chk[rstart:rstart+rsz])
import subprocess
r = subprocess.run(['cpio','-it'], input=d2, capture_output=True)
names = r.stdout.decode('utf-8','replace').split('\n')
ok = 'init.target.rc' in names
print('verify OK: %d entries, target_rc present: %s' % (len(names), ok))
assert ok
