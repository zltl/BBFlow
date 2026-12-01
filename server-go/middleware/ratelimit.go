package middleware

import (
	"net/http"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

type rateLimiter struct {
	mu              sync.Mutex
	requests        map[string][]time.Time
	limit           int
	window          time.Duration
	lastCleanup     time.Time
	cleanupInterval time.Duration
}

func newRateLimiter(limit int, window time.Duration) *rateLimiter {
	cleanupInterval := window * 2
	if cleanupInterval < time.Second {
		cleanupInterval = time.Second
	}
	if cleanupInterval > 5*time.Minute {
		cleanupInterval = 5 * time.Minute
	}
	return &rateLimiter{
		requests:        make(map[string][]time.Time),
		limit:           limit,
		window:          window,
		lastCleanup:     time.Now(),
		cleanupInterval: cleanupInterval,
	}
}

func (rl *rateLimiter) cleanupLocked(now time.Time) {
	windowStart := now.Add(-rl.window)
	for k, timestamps := range rl.requests {
		valid := timestamps[:0]
		for _, t := range timestamps {
			if t.After(windowStart) {
				valid = append(valid, t)
			}
		}
		if len(valid) == 0 {
			delete(rl.requests, k)
		} else {
			rl.requests[k] = valid
		}
	}
	rl.lastCleanup = now
}

func (rl *rateLimiter) startPeriodicCleanup() {
	interval := rl.cleanupInterval
	if interval < time.Minute {
		interval = time.Minute
	}
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for now := range ticker.C {
			rl.mu.Lock()
			rl.cleanupLocked(now)
			rl.mu.Unlock()
		}
	}()
}

func (rl *rateLimiter) allow(key string) bool {
	rl.mu.Lock()
	defer rl.mu.Unlock()

	now := time.Now()
	if now.Sub(rl.lastCleanup) >= rl.cleanupInterval || len(rl.requests) >= 10000 {
		rl.cleanupLocked(now)
	}

	windowStart := now.Add(-rl.window)

	// Filter requests within window
	var valid []time.Time
	for _, t := range rl.requests[key] {
		if t.After(windowStart) {
			valid = append(valid, t)
		}
	}

	if len(valid) >= rl.limit {
		if len(valid) == 0 {
			delete(rl.requests, key)
		} else {
			rl.requests[key] = valid
		}
		return false
	}

	rl.requests[key] = append(valid, now)
	return true
}

func RateLimitMiddleware(limit int, window time.Duration) gin.HandlerFunc {
	limiter := newRateLimiter(limit, window)
	limiter.startPeriodicCleanup()

	return func(c *gin.Context) {
		key := c.GetString("openid")
		if key == "" {
			key = c.ClientIP()
		}

		if !limiter.allow(key) {
			c.JSON(http.StatusTooManyRequests, gin.H{"error": "Too many requests, please try again later."})
			c.Abort()
			return
		}

		c.Next()
	}
}

// RecordLimiter - 10 req/min
func RecordLimiter() gin.HandlerFunc {
	return RateLimitMiddleware(10, time.Minute)
}

// HistoryLimiter - 60 req/min
func HistoryLimiter() gin.HandlerFunc {
	return RateLimitMiddleware(60, time.Minute)
}

// ShareGenLimiter - 5 req/min
func ShareGenLimiter() gin.HandlerFunc {
	return RateLimitMiddleware(5, time.Minute)
}

// ShareViewLimiter - 30 req/min
func ShareViewLimiter() gin.HandlerFunc {
	return RateLimitMiddleware(30, time.Minute)
}
