package main

import (
	"log"
	"net"
	"strings"
	"time"

	"golang.org/x/net/dns/dnsmessage"
)

// A deliberately tiny mDNS responder: it answers A queries for <name>.local
// and nothing else. That is all macOS needs for `ssh root@kobo.local`.
//
// The Kobo's Wi-Fi comes and goes (Nickel idles it, takeover power-cycles the
// chip, suspend drops it), and a multicast membership dies with the interface.
// So the socket is rebuilt whenever the interface's address changes.

var mdnsGroup = &net.UDPAddr{IP: net.IPv4(224, 0, 0, 251), Port: 5353}

func mdnsLoop(name, ifaceName string) {
	fqdn := strings.ToLower(name) + ".local."
	var conn *net.UDPConn
	var cur string
	for ; ; time.Sleep(3 * time.Second) {
		ifi, ip := pickIface(ifaceName)
		key := ""
		if ip != nil {
			key = ifi.Name + "/" + ip.String()
		}
		if key == cur {
			continue
		}
		if conn != nil {
			conn.Close()
			conn = nil
		}
		cur = key
		if ip == nil {
			log.Printf("mdns: network down")
			continue
		}
		c, err := net.ListenMulticastUDP("udp4", ifi, mdnsGroup)
		if err != nil {
			log.Printf("mdns: listen on %s: %v", ifi.Name, err)
			cur = "" // retry next tick
			continue
		}
		conn = c
		log.Printf("mdns: %s -> %s on %s", fqdn, ip, ifi.Name)
		go mdnsServe(c, fqdn, ip)
	}
}

// pickIface returns the named interface and its IPv4 address if it is up, or
// (when name is empty or missing) the first non-loopback interface that is.
func pickIface(name string) (*net.Interface, net.IP) {
	try := func(ifi *net.Interface) net.IP {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagLoopback != 0 || ifi.Flags&net.FlagMulticast == 0 {
			return nil
		}
		addrs, _ := ifi.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok {
				if v4 := n.IP.To4(); v4 != nil && !v4.IsLinkLocalUnicast() {
					return v4
				}
			}
		}
		return nil
	}
	if name != "" {
		if ifi, err := net.InterfaceByName(name); err == nil {
			return ifi, try(ifi)
		}
	}
	ifis, _ := net.Interfaces()
	for i := range ifis {
		if ip := try(&ifis[i]); ip != nil {
			return &ifis[i], ip
		}
	}
	return nil, nil
}

func mdnsServe(c *net.UDPConn, fqdn string, ip net.IP) {
	answer := func(id uint16) []byte {
		n, err := dnsmessage.NewName(fqdn)
		if err != nil {
			return nil
		}
		var a [4]byte
		copy(a[:], ip.To4())
		msg := dnsmessage.Message{
			Header: dnsmessage.Header{ID: id, Response: true, Authoritative: true},
			Answers: []dnsmessage.Resource{{
				// Class with the cache-flush bit set, as mDNS wants for unique records.
				Header: dnsmessage.ResourceHeader{Name: n, Type: dnsmessage.TypeA, Class: dnsmessage.ClassINET | 0x8000, TTL: 120},
				Body:   &dnsmessage.AResource{A: a},
			}},
		}
		b, _ := msg.Pack()
		return b
	}
	// Announce ourselves so resolvers that asked while we were down learn fast.
	if b := answer(0); b != nil {
		c.WriteToUDP(b, mdnsGroup)
	}
	buf := make([]byte, 9000)
	for {
		n, src, err := c.ReadFromUDP(buf)
		if err != nil {
			return // socket closed by mdnsLoop
		}
		var p dnsmessage.Parser
		h, err := p.Start(buf[:n])
		if err != nil || h.Response {
			continue
		}
		for {
			q, err := p.Question()
			if err != nil {
				break
			}
			if strings.ToLower(q.Name.String()) != fqdn {
				continue
			}
			if q.Type != dnsmessage.TypeA && q.Type != dnsmessage.TypeALL {
				continue
			}
			b := answer(h.ID)
			if b == nil {
				break
			}
			// Top bit of the class = "unicast response wanted" (QU). Legacy
			// resolvers on a non-5353 source port always get unicast.
			if uint16(q.Class)&0x8000 != 0 || src.Port != 5353 {
				c.WriteToUDP(b, src)
			}
			c.WriteToUDP(b, mdnsGroup)
			break
		}
	}
}
