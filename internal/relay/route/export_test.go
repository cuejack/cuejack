package route

import "time"

// Streak returns host's failure streak and the rest of its cooldown.
func (m *Memory) Streak(peer, host string) (int, time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.peers[peer]
	if p == nil || p.addrs[host] == nil {
		return 0, 0
	}
	e := p.addrs[host]
	return e.streak, max(0, time.Until(e.until))
}

// Addresses returns how many addresses the memory keeps for peer.
func (m *Memory) Addresses(peer string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.peers[peer]; p != nil {
		return len(p.addrs)
	}
	return 0
}

const MaxAddresses = maxAddresses
