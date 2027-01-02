package store

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"
)

// Memory untuk mencoba di komputer sendiri tanpa PostgreSQL. Semua isinya hilang saat API dimatikan.
type Memory struct {
	Now func() time.Time

	mu         sync.Mutex
	tickets    map[string]memoryTicket      // kunci: PlayerId
	characters map[string][]memoryCharacter // kunci: PlayerId
	deleted    map[string]string            // ID karakter > PlayerId
	banned     map[string]bool
	known      map[string]bool
	identities map[string]*memoryIdentity
	sessions   map[[32]byte]*memorySession
	linked     int
}

type memoryTicket struct {
	hash    [32]byte
	expires time.Time
}

type memoryCharacter struct {
	world            WorldState
	gameplayRevision int64
	Character
	region string
	played time.Time
}

func NewMemory() *Memory {
	return &Memory{
		Now:        time.Now,
		tickets:    map[string]memoryTicket{},
		characters: map[string][]memoryCharacter{},
		deleted:    map[string]string{},
		banned:     map[string]bool{},
		known:      map[string]bool{},
		identities: map[string]*memoryIdentity{},
		sessions:   map[[32]byte]*memorySession{},
	}
}

func (m *Memory) IssueTicket(_ context.Context, playerID string, hash [32]byte, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.known[playerID] = true
	if m.banned[playerID] {
		delete(m.tickets, playerID)
		return ErrBanned
	}
	m.tickets[playerID] = memoryTicket{hash, m.Now().Add(ttl)}
	return nil
}

func (m *Memory) RedeemTicket(_ context.Context, hash [32]byte, region string) (string, []Character, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for playerID, ticket := range m.tickets {
		if ticket.hash != hash {
			continue
		}
		delete(m.tickets, playerID)
		if !ticket.expires.After(m.Now()) {
			return "", nil, ErrTicketInvalid
		}
		if m.banned[playerID] {
			return "", nil, ErrBanned
		}
		return playerID, m.in(playerID, region), nil
	}
	return "", nil, ErrTicketInvalid
}

// in dipanggil dengan mu terkunci, dan tidak pernah mengembalikan nil.
func (m *Memory) in(playerID, region string) []Character {
	found := []Character{}
	for _, c := range m.characters[playerID] {
		if c.region == region {
			found = append(found, c.Character)
		}
	}
	return found
}

func (m *Memory) Regions(_ context.Context, playerID string) ([]RegionSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.banned[playerID] {
		return nil, ErrBanned
	}
	regions := []RegionSummary{}
	for _, c := range m.characters[playerID] {
		i := slices.IndexFunc(regions, func(r RegionSummary) bool { return r.ID == c.region })
		if i < 0 {
			regions = append(regions, RegionSummary{ID: c.region})
			i = len(regions) - 1
		}
		regions[i].Characters++
		if c.played.After(regions[i].LastPlayed) {
			regions[i].LastPlayed = c.played
		}
	}
	slices.SortFunc(regions, func(a, b RegionSummary) int {
		return cmp.Or(b.LastPlayed.Compare(a.LastPlayed), strings.Compare(a.ID, b.ID))
	})
	return regions, nil
}

func (m *Memory) EnterWorld(_ context.Context, playerID, characterID, region string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.characters[playerID] {
		if c.ID == characterID && c.region == region {
			m.characters[playerID][i].played = m.Now()
			return nil
		}
	}
	return ErrNoCharacter
}

func (m *Memory) CreateCharacter(_ context.Context, playerID string, c NewCharacter) (Character, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.known[playerID] {
		return Character{}, ErrUnknownPlayer
	}
	if made, done, err := checkSlots(m.in(playerID, c.Region), c); done || err != nil {
		return made, err
	}
	for _, list := range m.characters {
		for _, other := range list {
			if strings.EqualFold(other.Name, c.Name) {
				return Character{}, ErrNameTaken
			}
		}
	}
	id := make([]byte, 16)
	rand.Read(id)
	made := Character{ID: fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:]),
		Name: c.Name, ClassID: c.ClassID, Level: 1, MapID: c.MapID}
	m.characters[playerID] = append(m.characters[playerID], memoryCharacter{Character: made, region: c.Region})
	return made, nil
}

func (m *Memory) DeleteCharacter(_ context.Context, playerID, characterID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.deleted[characterID] == playerID {
		return nil
	}
	own := m.characters[playerID]
	i := slices.IndexFunc(own, func(c memoryCharacter) bool { return c.ID == characterID })
	if i < 0 {
		return ErrNoCharacter
	}
	m.characters[playerID] = slices.Delete(slices.Clone(own), i, i+1)
	m.deleted[characterID] = playerID
	return nil
}

// SetBanned dan AddCharacter hanya dipakai pengujian.
func (m *Memory) SetBanned(playerID string, banned bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.banned[playerID] = banned
}

func (m *Memory) AddCharacter(playerID, region string, c Character) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.characters[playerID] = append(m.characters[playerID], memoryCharacter{Character: c, region: region})
}

func (m *Memory) Ping(context.Context) error { return nil }
func (m *Memory) Close()                     {}
