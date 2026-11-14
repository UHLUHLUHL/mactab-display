package main

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	mdnsServiceType   = "_mactab-input._tcp.local."
	mdnsAddr          = "224.0.0.251:5353"
	beaconServicePort = 49201
)

// UDPBeacon broadcasts periodic discovery announcements and answers MACTAB_DISCOVER probes on UDP 49201.
type UDPBeacon struct {
	name   string
	port   int
	stopCh chan struct{}
	wg     sync.WaitGroup
}

func NewUDPBeacon(name string, port int) *UDPBeacon {
	return &UDPBeacon{
		name:   name,
		port:   port,
		stopCh: make(chan struct{}),
	}
}

func (b *UDPBeacon) Start() error {
	addr := &net.UDPAddr{IP: net.IPv4zero, Port: beaconServicePort}
	conn, err := net.ListenUDP("udp4", addr)
	if err != nil {
		return err
	}
	payload, _ := json.Marshal(map[string]any{
		"service": "mactab-input",
		"name":    b.name,
		"port":    b.port,
	})
	bcast := &net.UDPAddr{IP: net.IPv4bcast, Port: beaconServicePort}

	b.wg.Add(2)
	go func() {
		defer b.wg.Done()
		defer conn.Close()
		_, _ = conn.WriteToUDP(payload, bcast)
		ticker := time.NewTicker(1500 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-b.stopCh:
				return
			case <-ticker.C:
				_, _ = conn.WriteToUDP(payload, bcast)
			}
		}
	}()

	go func() {
		defer b.wg.Done()
		buf := make([]byte, 512)
		for {
			n, remote, err := conn.ReadFromUDP(buf)
			if err != nil {
				return
			}
			if strings.Contains(string(buf[:n]), "MACTAB_DISCOVER") {
				_, _ = conn.WriteToUDP(payload, remote)
			}
		}
	}()
	return nil
}

func (b *UDPBeacon) Stop() {
	close(b.stopCh)
	b.wg.Wait()
}

// MDNSAdvertiser responds to Bonjour queries for _mactab-input._tcp.local.
// without requiring external libraries or Bonjour Print Services on Windows.
type MDNSAdvertiser struct {
	instanceName string
	hostName     string
	port         int
	txt          []string

	stopCh chan struct{}
	wg     sync.WaitGroup
}

func NewMDNSAdvertiser(instanceName string, port int, txt []string) *MDNSAdvertiser {
	clean := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' {
			return r
		}
		return '-'
	}, instanceName)
	if clean == "" {
		clean = "Windows-PC"
	}
	return &MDNSAdvertiser{
		instanceName: instanceName,
		hostName:     clean + ".local.",
		port:         port,
		txt:          txt,
		stopCh:       make(chan struct{}),
	}
}

func (a *MDNSAdvertiser) Start() error {
	addr, err := net.ResolveUDPAddr("udp4", mdnsAddr)
	if err != nil {
		return err
	}
	conn, err := net.ListenMulticastUDP("udp4", nil, addr)
	if err != nil {
		return fmt.Errorf("mDNS listen failed (port 5353): %w", err)
	}

	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		defer conn.Close()

		// Send an initial unsolicited announcement.
		a.broadcastResponse(conn, addr)

		buf := make([]byte, 2048)
		for {
			select {
			case <-a.stopCh:
				return
			default:
			}
			n, _, err := conn.ReadFromUDP(buf)
			if err != nil {
				select {
				case <-a.stopCh:
					return
				default:
					continue
				}
			}
			if a.matchesQuery(buf[:n]) {
				a.broadcastResponse(conn, addr)
			}
		}
	}()
	return nil
}

func (a *MDNSAdvertiser) Stop() {
	close(a.stopCh)
	a.wg.Wait()
}

func (a *MDNSAdvertiser) matchesQuery(pkt []byte) bool {
	if len(pkt) < 12 {
		return false
	}
	flags := binary.BigEndian.Uint16(pkt[2:4])
	if flags&0x8000 != 0 {
		return false // response, not query
	}
	qdcount := int(binary.BigEndian.Uint16(pkt[4:6]))
	offset := 12
	for i := 0; i < qdcount && offset < len(pkt); i++ {
		name, next := decodeDNSName(pkt, offset)
		if next+4 > len(pkt) {
			break
		}
		offset = next + 4
		lower := strings.ToLower(name)
		if lower == mdnsServiceType ||
			lower == strings.ToLower(a.serviceInstanceName()) ||
			lower == strings.ToLower(a.hostName) ||
			lower == "_services._dns-sd._udp.local." {
			return true
		}
	}
	return false
}

func (a *MDNSAdvertiser) serviceInstanceName() string {
	return a.instanceName + "." + mdnsServiceType
}

func (a *MDNSAdvertiser) broadcastResponse(conn *net.UDPConn, dst *net.UDPAddr) {
	ip := preferredLocalIPv4()
	if ip == nil {
		return
	}
	pkt := a.buildResponsePacket(ip)
	if _, err := conn.WriteToUDP(pkt, dst); err != nil {
		log.Printf("mDNS send warning: %v", err)
	}
}

func (a *MDNSAdvertiser) buildResponsePacket(ip net.IP) []byte {
	ip4 := ip.To4()
	if ip4 == nil {
		return nil
	}

	var b []byte
	// Header: ID=0, Flags=0x8400 (Response, Authoritative), QD=0, AN=4, NS=0, AR=0
	b = append(b, 0, 0, 0x84, 0x00, 0, 0, 0, 4, 0, 0, 0, 0)

	svc := encodeDNSName(mdnsServiceType)
	inst := encodeDNSName(a.serviceInstanceName())
	host := encodeDNSName(a.hostName)

	// 1. PTR: _mactab-input._tcp.local. -> <instance>._mactab-input._tcp.local.
	b = appendRR(b, svc, 12, 0x0001, 120, inst)
	// 2. SRV: <instance> -> host:port
	var srvData []byte
	srvData = binary.BigEndian.AppendUint16(srvData, 0) // priority
	srvData = binary.BigEndian.AppendUint16(srvData, 0) // weight
	srvData = binary.BigEndian.AppendUint16(srvData, uint16(a.port))
	srvData = append(srvData, host...)
	b = appendRR(b, inst, 33, 0x8001, 120, srvData)
	// 3. TXT: <instance> -> txt records
	var txtData []byte
	for _, t := range a.txt {
		if len(t) > 255 {
			t = t[:255]
		}
		txtData = append(txtData, byte(len(t)))
		txtData = append(txtData, []byte(t)...)
	}
	if len(txtData) == 0 {
		txtData = []byte{0}
	}
	b = appendRR(b, inst, 16, 0x8001, 120, txtData)
	// 4. A: host -> IPv4
	b = appendRR(b, host, 1, 0x8001, 120, ip4)

	return b
}

func appendRR(b, name []byte, rtype, rclass uint16, ttl uint32, rdata []byte) []byte {
	b = append(b, name...)
	b = binary.BigEndian.AppendUint16(b, rtype)
	b = binary.BigEndian.AppendUint16(b, rclass)
	b = binary.BigEndian.AppendUint32(b, ttl)
	b = binary.BigEndian.AppendUint16(b, uint16(len(rdata)))
	b = append(b, rdata...)
	return b
}

func encodeDNSName(name string) []byte {
	var out []byte
	for _, part := range strings.Split(strings.TrimSuffix(name, "."), ".") {
		if part == "" {
			continue
		}
		if len(part) > 63 {
			part = part[:63]
		}
		out = append(out, byte(len(part)))
		out = append(out, []byte(part)...)
	}
	out = append(out, 0)
	return out
}

func decodeDNSName(pkt []byte, offset int) (string, int) {
	var parts []string
	origOffset := offset
	jumped := false
	for steps := 0; steps < 32 && offset < len(pkt); steps++ {
		l := int(pkt[offset])
		if l == 0 {
			offset++
			break
		}
		if l&0xC0 == 0xC0 {
			if offset+1 >= len(pkt) {
				break
			}
			ptr := int(binary.BigEndian.Uint16(pkt[offset:offset+2]) & 0x3FFF)
			if !jumped {
				origOffset = offset + 2
				jumped = true
			}
			offset = ptr
			continue
		}
		offset++
		if offset+l > len(pkt) {
			break
		}
		parts = append(parts, string(pkt[offset:offset+l]))
		offset += l
	}
	if jumped {
		return strings.Join(parts, ".") + ".", origOffset
	}
	return strings.Join(parts, ".") + ".", offset
}

func preferredLocalIPv4() net.IP {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			ipNet, ok := addr.(*net.IPNet)
			if !ok {
				continue
			}
			ip4 := ipNet.IP.To4()
			if ip4 != nil && !ip4.IsLinkLocalUnicast() {
				return ip4
			}
		}
	}
	return nil
}
