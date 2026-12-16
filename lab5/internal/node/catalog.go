package node

import "net"

// Адреса остаются в сетевом каталоге. Группируем только карточки интерфейса.
func (n *Node) visibleGames() []GameEntry {
	type identity struct {
		name       string
		advertiser uint64
		localPort  string
	}
	seen := make(map[identity]int)
	games := make([]GameEntry, 0, len(n.games))
	for _, g := range n.games {
		key := identity{name: g.GameName, advertiser: g.AdvertiserID}
		if key.advertiser == 0 {
			host, port, err := net.SplitHostPort(g.Endpoint)
			if err != nil || !(n.localIPs[host] || net.ParseIP(host).IsLoopback()) {
				games = append(games, g)
				continue
			}
			key.localPort = port
		}
		if i, ok := seen[key]; ok {
			if preferGameAddress(g, games[i]) {
				games[i] = g
			}
			continue
		}
		seen[key] = len(games)
		games = append(games, g)
	}
	return games
}

func preferGameAddress(a, b GameEntry) bool {
	if (a.Source == "LAN") != (b.Source == "LAN") {
		return a.Source == "LAN"
	}
	return a.Endpoint < b.Endpoint
}
