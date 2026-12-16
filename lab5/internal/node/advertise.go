package node

import (
	"net"
	p "snakes/internal/protocol"
)

// У соседнего процесса на этом ноутбуке может быть адрес VPN или виртуального адаптера.
// Удалённому получателю сообщаем IP нашего интерфейса на маршруте к нему.
func (n *Node) advertiseLocalPeers(st *p.State, to int32) {
	recipient := player(st, to)
	if recipient == nil || n.localIPs[recipient.IP] || net.ParseIP(recipient.IP).IsLoopback() {
		return
	}
	dest := endpoint(*recipient)
	pr := n.s.peers[dest.String()]
	if pr == nil {
		return
	}
	for i := range st.Players {
		pl := &st.Players[i]
		if pl.ID == to || pl.ID == n.s.id || !(n.localIPs[pl.IP] || net.ParseIP(pl.IP).IsLoopback()) {
			continue
		}
		if pr.outboundIP == nil {
			local := n.conn.LocalAddr().(*net.UDPAddr).IP
			if local.IsUnspecified() {
				route, err := net.DialUDP("udp4", nil, dest)
				if err != nil {
					return
				}
				local = route.LocalAddr().(*net.UDPAddr).IP
				route.Close()
			}
			pr.outboundIP = local
		}
		pl.IP = pr.outboundIP.String()
	}
}
