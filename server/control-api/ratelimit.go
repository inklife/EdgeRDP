package main

import (
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Simple in-memory rate limiter for login attempts
type loginLimiter struct {
	mu                   sync.Mutex
	attempts             map[string]*loginAttempt // key: IP
	captchas             map[string]*captchaAttempt
	captchaAfterFailures int
	lockAfterFailures    int
}

type loginAttempt struct {
	count       int
	lastFail    time.Time
	lockedUntil time.Time
}

type captchaAttempt struct {
	question  string
	answer    string
	expiresAt time.Time
}

func newLoginLimiter(captchaAfterFailures, lockAfterFailures int) *loginLimiter {
	if captchaAfterFailures <= 0 {
		captchaAfterFailures = 3
	}
	if lockAfterFailures <= 0 {
		lockAfterFailures = 5
	}
	return &loginLimiter{
		attempts:             make(map[string]*loginAttempt),
		captchas:             make(map[string]*captchaAttempt),
		captchaAfterFailures: captchaAfterFailures,
		lockAfterFailures:    lockAfterFailures,
	}
}

func (l *loginLimiter) getIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (l *loginLimiter) isAllowed(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	// cleanup old entries
	for k, v := range l.attempts {
		if now.Sub(v.lastFail) > 30*time.Minute {
			delete(l.attempts, k)
		}
	}

	att, ok := l.attempts[ip]
	if !ok {
		return true
	}
	if now.Before(att.lockedUntil) {
		return false
	}
	return true
}

func (l *loginLimiter) recordFail(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()

	att, ok := l.attempts[ip]
	if !ok {
		att = &loginAttempt{}
		l.attempts[ip] = att
	}
	att.count++
	att.lastFail = time.Now()
	if att.count >= l.lockAfterFailures {
		att.lockedUntil = time.Now().Add(15 * time.Minute)
	}
}

func (l *loginLimiter) recordSuccess(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, ip)
}

func (l *loginLimiter) requiresCaptcha(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	att, ok := l.attempts[ip]
	if !ok {
		return false
	}
	return att.count >= l.captchaAfterFailures
}

func (l *loginLimiter) cleanupCaptchas(now time.Time) {
	for id, captcha := range l.captchas {
		if now.After(captcha.expiresAt) {
			delete(l.captchas, id)
		}
	}
}

func (l *loginLimiter) createCaptcha() (string, string, error) {
	id, err := randomToken(18)
	if err != nil {
		return "", "", err
	}
	left := 2 + randomInt(8)
	right := 1 + randomInt(9)
	question := captchaExpression(left, right)
	answer := captchaAnswer(left, right)

	l.mu.Lock()
	defer l.mu.Unlock()
	l.cleanupCaptchas(time.Now())
	l.captchas[id] = &captchaAttempt{
		question:  question,
		answer:    answer,
		expiresAt: time.Now().Add(5 * time.Minute),
	}
	return id, question, nil
}

func (l *loginLimiter) getCaptchaQuestion(id string) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cleanupCaptchas(time.Now())
	captcha, ok := l.captchas[id]
	if !ok {
		return "", false
	}
	return captcha.question, true
}

func (l *loginLimiter) verifyCaptcha(id, answer string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.cleanupCaptchas(time.Now())
	captcha, ok := l.captchas[id]
	if !ok {
		return false
	}
	delete(l.captchas, id)
	return strings.TrimSpace(answer) == captcha.answer
}
