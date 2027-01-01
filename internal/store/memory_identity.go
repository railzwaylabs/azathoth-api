package store

import (
	"context"
	"slices"
	"time"
)

type memoryIdentity struct {
	Identity
	owner, last string // last kosong = pemiliknya sendiri
	linked      int    // urutan ditautkan
}

type memorySession struct {
	player        string
	device        string // kunci di identities
	used, expires time.Time
}

func (m *Memory) Login(_ context.Context, who Identity, s NewSession, create bool) (string, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	account, created := m.identities[who.key()], false
	if account == nil {
		if !create {
			return "", false, ErrUnknownIdentity
		}
		playerID := newPlayerID()
		for m.known[playerID] {
			playerID = newPlayerID()
		}
		m.known[playerID] = true
		account, created = m.addIdentity(who, playerID), true
	}
	account.describe(who)
	playerID := account.opens()
	if m.banned[playerID] {
		for hash, session := range m.sessions {
			if session.player == playerID {
				delete(m.sessions, hash)
			}
		}
		return "", false, ErrBanned
	}
	m.sessions[s.Hash] = &memorySession{playerID, who.key(), m.Now(), m.Now().Add(s.TTL)}
	m.pruneSessions(playerID, s.Hash)
	return playerID, created, nil
}

func (m *Memory) addIdentity(who Identity, owner string) *memoryIdentity {
	m.linked++
	account := &memoryIdentity{Identity: who, owner: owner, linked: m.linked}
	m.identities[who.key()] = account
	return account
}

func (i *memoryIdentity) opens() string {
	if i.last != "" {
		return i.last
	}
	return i.owner
}

func (i *memoryIdentity) openWith(playerID string) {
	if i.last = playerID; playerID == i.owner {
		i.last = ""
	}
}

func (i *memoryIdentity) describe(who Identity) {
	if who.Name != "" {
		i.Name = who.Name
	}
	if who.Avatar != "" {
		i.Avatar = who.Avatar
	}
}

func (m *Memory) pruneSessions(playerID string, keep [32]byte) {
	type entry struct {
		hash [32]byte
		used time.Time
	}
	var own []entry
	for hash, session := range m.sessions {
		if session.player != playerID || hash == keep {
			continue
		}
		if !session.expires.After(m.Now()) {
			delete(m.sessions, hash)
			continue
		}
		own = append(own, entry{hash, session.used})
	}
	slices.SortFunc(own, func(a, b entry) int { return b.used.Compare(a.used) })
	for i := maxSessions - 1; i < len(own); i++ {
		delete(m.sessions, own[i].hash)
	}
}

func (m *Memory) Session(_ context.Context, hash [32]byte, ttl time.Duration) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	session := m.sessions[hash]
	if session == nil || !session.expires.After(m.Now()) {
		return "", ErrSessionInvalid
	}
	if m.banned[session.player] {
		return "", ErrBanned
	}
	session.used, session.expires = m.Now(), m.Now().Add(ttl)
	return session.player, nil
}

func (m *Memory) Links(_ context.Context, playerID string) ([]AccountLink, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var own []*memoryIdentity
	for _, account := range m.identities {
		if account.owner == playerID && account.Provider != ProviderGuest {
			own = append(own, account)
		}
	}
	slices.SortFunc(own, func(a, b *memoryIdentity) int { return a.linked - b.linked })
	links := []AccountLink{}
	for _, account := range own {
		links = append(links, AccountLink{account.Provider, account.Name, account.Avatar})
	}
	return links, nil
}

func (m *Memory) Link(_ context.Context, hash [32]byte, who Identity, switchTo string) (LinkResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	session := m.sessions[hash]
	if session == nil || !session.expires.After(m.Now()) {
		return LinkResult{}, ErrSessionInvalid
	}
	current, device := session.player, m.identities[session.device]
	if m.banned[current] {
		return LinkResult{}, ErrBanned
	}

	account := m.identities[who.key()]
	if account == nil {
		if who.Provider == ProviderUnity {
			for _, other := range m.identities {
				if other.Provider == ProviderUnity && other.owner == current {
					return LinkResult{}, ErrAlreadyLinked
				}
			}
		}
		account = m.addIdentity(who, current)
	}
	result := LinkResult{PlayerID: account.owner}
	if account.owner != current {
		if switchTo != account.owner {
			result.Current, result.Other = m.summary(current), m.summary(account.owner)
			return result, ErrLinkedToOther
		}
		if m.banned[account.owner] {
			return LinkResult{}, ErrOtherAccountBanned
		}
		session.player, session.used = account.owner, m.Now()
		device.openWith(account.owner)
		m.pruneSessions(account.owner, hash)
		result.Switched = true
	}
	if !who.onDevice() {
		return result, nil
	}
	account.describe(who)
	account.openWith(account.owner)
	session.device = who.key()
	if device.Provider == ProviderGuest && who.Provider != ProviderGuest && !result.Switched && device.owner == account.owner {
		delete(m.identities, device.key())
		for other, s := range m.sessions {
			if s.device == device.key() {
				delete(m.sessions, other)
			}
		}
	}
	return result, nil
}

func (m *Memory) summary(playerID string) AccountSummary {
	own := slices.Clone(m.characters[playerID])
	slices.SortStableFunc(own, func(a, b memoryCharacter) int { return b.played.Compare(a.played) })
	summary := AccountSummary{playerID, []CharacterName{}}
	for _, c := range own[:min(len(own), 20)] {
		summary.Characters = append(summary.Characters, CharacterName{c.Name, c.ClassID, c.region})
	}
	return summary
}
