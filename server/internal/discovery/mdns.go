package discovery

import (
	"log"
	"net"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/grandcat/zeroconf"
)

// ServiceType is the mDNS service type advertised on the local network.
// Android clients use NsdManager to discover services of this type.
const ServiceType = "_androidmac._tcp"

// watchEvery is how often the advertisement checks the Mac's addresses.
const watchEvery = 5 * time.Second

// Service manages the mDNS advertisement for the server.
//
// zeroconf fixes the interfaces and addresses it answers with when it
// registers, so after the Mac joins another Wi‑Fi network the service would
// keep announcing the old address (or nothing). Service watches the address
// set and registers again when it changes.
type Service struct {
	instance string
	port     int
	txt      []string

	mu     sync.Mutex
	server *zeroconf.Server
	addrs  string
	stop   chan struct{}
	done   chan struct{}
}

// NewService registers a new mDNS service on the local network with the given
// instance name and port. The service is discoverable immediately after creation.
func NewService(instanceName string, port int) (*Service, error) {
	return NewServiceTXT(instanceName, port, []string{"version=1.0"})
}

// NewServiceTXT is NewService with explicit TXT records. Protocol v2
// servers advertise "proto=2"; v2 tablets skip services without it.
func NewServiceTXT(instanceName string, port int, txt []string) (*Service, error) {
	s := &Service{instance: instanceName, port: port, txt: txt, addrs: addressSet(),
		stop: make(chan struct{}), done: make(chan struct{})}
	server, err := s.register()
	if err != nil {
		return nil, err
	}
	s.server = server
	go s.watch()
	return s, nil
}

func (s *Service) register() (*zeroconf.Server, error) {
	return zeroconf.Register(s.instance, ServiceType, "local.", s.port, s.txt, nil)
}

func (s *Service) watch() {
	defer close(s.done)
	t := time.NewTicker(watchEvery)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
		}
		now := addressSet()
		s.mu.Lock()
		if now == s.addrs {
			s.mu.Unlock()
			continue
		}
		if s.server != nil {
			s.server.Shutdown()
			s.server = nil
		}
		server, err := s.register()
		if err != nil {
			// No usable interface yet (Wi‑Fi still joining): try on the next tick.
			log.Printf("mDNS: addresses changed, registering again failed: %v", err)
			s.mu.Unlock()
			continue
		}
		s.server, s.addrs = server, now
		s.mu.Unlock()
		log.Printf("mDNS: addresses changed, advertising again on %s", now)
	}
}

// addressSet lists the global unicast addresses of up, multicast-capable
// interfaces, the ones zeroconf announces.
func addressSet() string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return ""
	}
	var out []string
	for _, ifi := range ifaces {
		if ifi.Flags&net.FlagUp == 0 || ifi.Flags&net.FlagMulticast == 0 || ifi.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifi.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.IsGlobalUnicast() {
				out = append(out, ifi.Name+"="+n.IP.String())
			}
		}
	}
	sort.Strings(out)
	return strings.Join(out, ",")
}

// Stop shuts down the mDNS advertisement gracefully.
func (s *Service) Stop() {
	select {
	case <-s.stop:
		return
	default:
		close(s.stop)
	}
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.server != nil {
		s.server.Shutdown()
		s.server = nil
	}
}
