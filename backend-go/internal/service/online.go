package service

import (
	"sort"
	"strings"
	"sync"
	"time"
)

type OnlineUser struct {
	UserID         uint      `json:"userId"`
	Username       string    `json:"username"`
	Nickname       string    `json:"nickname"`
	SessionID      string    `json:"-"`
	IPAddress      string    `json:"ipAddress"`
	LoginTime      time.Time `json:"loginTime"`
	LastActiveTime time.Time `json:"lastActiveTime"`
}

type OnlineUserService struct {
	mu    sync.RWMutex
	users map[uint]*OnlineUser
}

func NewOnlineUserService() *OnlineUserService {
	return &OnlineUserService{users: map[uint]*OnlineUser{}}
}

const (
	onlineTimeout = 30 * time.Minute
	onlineMaxSize = 5000
)

func NewOnlineUserServiceWithCleanup() *OnlineUserService {
	s := NewOnlineUserService()
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			s.mu.Lock()
			s.cleanupLocked()
			s.mu.Unlock()
		}
	}()
	return s
}

func (s *OnlineUserService) UserOnline(userID uint, username, nickname, sessionID, ip string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked()
	if _, exists := s.users[userID]; !exists && len(s.users) >= onlineMaxSize {
		return
	}
	s.users[userID] = &OnlineUser{UserID: userID, Username: username, Nickname: nickname,
		SessionID: sessionID, IPAddress: ip, LoginTime: time.Now(), LastActiveTime: time.Now()}
}

func (s *OnlineUserService) cleanupLocked() {
	now := time.Now()
	for id, u := range s.users {
		if now.Sub(u.LastActiveTime) > onlineTimeout {
			delete(s.users, id)
		}
	}
}

func (s *OnlineUserService) UserOffline(userID uint) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.users, userID)
}

func (s *OnlineUserService) UpdateActivity(userID uint) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u, ok := s.users[userID]; ok {
		u.LastActiveTime = time.Now()
	}
}

func (s *OnlineUserService) IsOnline(userID uint) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	u, ok := s.users[userID]
	if !ok {
		return false
	}
	if time.Since(u.LastActiveTime) > onlineTimeout {
		delete(s.users, userID)
		return false
	}
	return true
}

func (s *OnlineUserService) List() []OnlineUser {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.cleanupLocked()
	out := make([]OnlineUser, 0, len(s.users))
	for _, u := range s.users {
		copyUser := *u
		copyUser.Username = maskOnlineValue(copyUser.Username)
		copyUser.IPAddress = maskOnlineIP(copyUser.IPAddress)
		out = append(out, copyUser)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LoginTime.After(out[j].LoginTime) })
	return out
}

func maskOnlineValue(value string) string {
	if value == "" {
		return ""
	}
	runes := []rune(value)
	if len(runes) <= 2 {
		return "***"
	}
	return string(runes[:2]) + "***"
}

func maskOnlineIP(value string) string {
	if value == "" {
		return ""
	}
	if idx := strings.LastIndex(value, "."); idx > 0 {
		return value[:idx] + ".*"
	}
	if idx := strings.LastIndex(value, ":"); idx > 0 {
		return value[:idx] + ":*"
	}
	return "***"
}
