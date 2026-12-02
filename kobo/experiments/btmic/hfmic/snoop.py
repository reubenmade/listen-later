# snoop.py BTSNOOP_FILE [-v]: summarise a btsnoop (H4) capture from the Kobo:
# HCI commands/events (vendor commands in full), synchronous-connection
# parameters, AT commands seen on RFCOMM, and whether any SCO data packets
# crossed HCI. Peer/local addresses are not printed.
import sys, struct, re
d = open(sys.argv[1],'rb').read()
verbose = '-v' in sys.argv
assert d[:8] == b'btsnoop\0', d[:8]
ver, dl = struct.unpack('>II', d[8:16])
off = 16; n = 0
sco = {'tx':0,'rx':0,'bytes':0}
OP = {0x0405:'Create_Connection',0x0428:'Setup_Synchronous_Connection',0x0429:'Accept_Synchronous_Connection_Request',
      0x043d:'Enhanced_Setup_Synchronous_Connection',0x043e:'Enhanced_Accept_Synchronous_Connection',0x0406:'Disconnect',
      0x0c1c:'Write_Page_Scan_Activity',0x0c26:'Write_Voice_Setting', 0x0411:'Auth_Requested',0x0413:'Set_Conn_Encryption',
      0x040b:'Link_Key_Request_Reply',0x0419:'Remote_Name_Request',0x041b:'Read_Remote_Supported_Features',0x041c:'Read_Remote_Ext_Features',
      0x0c2f:'Write_SCO_Flow_Control_Enable',0x0c25:'Read_Voice_Setting',0x080c:'Read_Link_Policy',0x080d:'Write_Link_Policy_Settings',0x080f:'Write_Default_Link_Policy',0x0c1a:'Write_Scan_Enable',0x0c1c:'Write_Page_Scan_Activity',0x0c47:'Write_Page_Scan_Type',0x0c18:'Write_Page_Timeout',0x0c1e:'Write_Inquiry_Scan_Activity',0x0c43:'Write_Inquiry_Scan_Type',0x0803:'Sniff_Mode',0x0804:'Exit_Sniff_Mode',0x0811:'Sniff_Subrating',0x080b:'Switch_Role'}
EV = {0x03:'Connection_Complete',0x05:'Disconnection_Complete',0x0e:'Command_Complete',0x0f:'Command_Status',0x2c:'Synchronous_Connection_Complete',
      0x2d:'Synchronous_Connection_Changed',0x04:'Connection_Request',0x13:'Num_Completed_Packets',0x14:'Mode_Change',0x17:'Link_Key_Request',0x18:'Link_Key_Notification',0x08:'Encryption_Change',0x06:'Auth_Complete',0x0b:'Read_Remote_Features_Complete',0x23:'Read_Remote_Ext_Features_Complete',0x07:'Remote_Name_Request_Complete',0x12:'Role_Change',0x1b:'Max_Slots_Change',0xff:'Vendor'}
t0=None
air = {0:'u-law',1:'A-law',2:'CVSD',3:'transparent(mSBC)'}
def ts(t):
    return '%8.3f' % ((t-t0)/1e6)
while off + 24 <= len(d):
    olen, ilen, flags, drops, t = struct.unpack('>IIIIq', d[off:off+24])
    pkt = d[off+24:off+24+ilen]; off += 24+ilen; n += 1
    if t0 is None: t0=t
    rx = flags & 1
    typ = pkt[0]; p = pkt[1:]
    dirn = 'RX' if rx else 'TX'
    if typ == 1:
        op, plen = struct.unpack('<HB', p[:3])
        ogf, ocf = op >> 10, op & 0x3ff
        name = OP.get(op, 'VENDOR 0x%03x' % ocf if ogf == 0x3f else 'ogf%x/ocf%03x' % (ogf, ocf))
        args = p[3:3+plen]
        if op in (0x0405,0x0409,0x040a,0x040b,0x040c,0x0419,0x042b,0x042c,0x042d,0x0434,0xfc1a): args = b''  # carry addresses or keys
        if ogf == 0x3f or op in (0x0428,0x0429,0x043d,0x043e,0x0c26) or verbose:
            print(ts(t), 'CMD', name, args.hex())
        else:
            print(ts(t), 'CMD', name)
    elif typ == 4:
        ev, plen = p[0], p[1]; a = p[2:2+plen]
        name = EV.get(ev, 'ev0x%02x' % ev)
        if ev == 0x13: continue
        if ev == 0x2c:
            st, h = a[0], struct.unpack('<H', a[1:3])[0]
            lt, ti, rw, rxl, txl, am = a[9], a[10], a[11], struct.unpack('<H',a[12:14])[0], struct.unpack('<H',a[14:16])[0], a[16]
            print(ts(t), 'EVT', name, 'status=0x%02x handle=0x%x link_type=%s Tsco=%d Wesco=%d rx_len=%d tx_len=%d air_mode=%s' % (st, h, {0:'SCO',2:'eSCO'}.get(lt,lt), ti, rw, rxl, txl, air.get(am,am)))
        elif ev in (0x0e,):
            op = struct.unpack('<H', a[1:3])[0]
            print(ts(t), 'EVT', name, OP.get(op, '0x%04x'%op), 'status=0x%02x' % a[3], a[4:12].hex() if (op>>10)==0x3f else '')
        elif ev == 0x0f:
            op = struct.unpack('<H', a[2:4])[0]
            print(ts(t), 'EVT', name, OP.get(op, '0x%04x'%op), 'status=0x%02x' % a[0])
        elif ev == 0x03:
            print(ts(t), 'EVT', name, 'status=0x%02x handle=0x%x link_type=%d' % (a[0], struct.unpack('<H',a[1:3])[0], a[9]))
        elif ev == 0x04:
            print(ts(t), 'EVT', name, 'class=%s link_type=%d' % (a[6:9][::-1].hex(), a[9]))
        elif ev == 0x05:
            print(ts(t), 'EVT', name, 'status=0x%02x handle=0x%x reason=0x%02x' % (a[0], struct.unpack('<H',a[1:3])[0], a[3]))
        elif ev == 0xff:
            print(ts(t), 'EVT Vendor', a[:24].hex())
        else:
            print(ts(t), 'EVT', name, a[:1].hex())
    elif typ == 2:
        h = struct.unpack('<H', p[:2])[0]; dl_ = struct.unpack('<H', p[2:4])[0]
        l = p[4:]
        if len(l) >= 4:
            ln, cid = struct.unpack('<HH', l[:4]); pl = l[4:]
            txt = ''
            if cid == 1:
                txt = 'L2CAP-SIG code=0x%02x %s' % (pl[0], pl[:12].hex())
            else:
                # RFCOMM UIH with AT text?
                m = re.findall(rb'(AT[\x20-\x7e]+|\+[A-Z]+[\x20-\x7e]*|OK|ERROR|RING)', pl)
                if m: txt = 'AT: ' + ' | '.join(x.decode() for x in m)
                elif verbose or len(pl) < 64: txt = 'cid=0x%04x %s' % (cid, pl[:48].hex())
                else: txt = 'cid=0x%04x len=%d' % (cid, len(pl))
            print(ts(t), 'ACL', dirn, 'h=0x%x' % (h & 0xfff), txt)
    elif typ == 3:
        sco['rx' if rx else 'tx'] += 1; sco['bytes'] += len(p) - 3
    else:
        print(ts(t), 'type', typ, pkt[:16].hex())
print('packets', n, 'SCO data packets over HCI:', sco)
