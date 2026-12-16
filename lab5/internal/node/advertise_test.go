package node

import (
	"net"
	"testing"
)

func TestRemoteDeputySeesLANAddressOfSecondLocalProcess(t *testing.T) {
	n := hostNode(t)
	n.localIPs = map[string]bool{"172.21.0.1": true, "192.168.1.10": true}
	for i, ip := range []string{"192.168.1.20", "172.21.0.1", "192.168.1.20"} {
		addr := &net.UDPAddr{IP: net.ParseIP(ip), Port: 41000 + i}
		inject(t, n, joinMessage(int64(10+i)), addr)
		n.s.peers[addr.String()].outboundIP = net.ParseIP("192.168.1.10")
	}
	st := n.stateMessage(2).State
	other := player(st, 3)
	if other.IP != "192.168.1.10" || other.Port != 41001 {
		t.Fatalf("адрес второго процесса у заместителя: %+v", other)
	}
	if player(n.s.state, 3).IP != "172.21.0.1" || player(st, 4).IP != "192.168.1.20" {
		t.Fatal("изменён адрес для действующего ведущего или другого ноутбука")
	}
}
