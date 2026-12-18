package downloader

import (
	"context"
	"sync"
	"time"
)

// Limiter implements a thread-safe token-bucket bandwidth limiter.
// A rate <= 0 disables throttling.
type Limiter struct {
	mu     sync.Mutex
	rate   float64 // bytes per second
	burst  float64
	tokens float64
	last   time.Time
}

// NewLimiter creates a bandwidth limiter for bytesPerSec (0 = unlimited).
func NewLimiter(bytesPerSec int64) *Limiter {
	l := &Limiter{}
	l.SetRate(bytesPerSec)
	return l
}

// SetRate updates the rate limit dynamically.
func (l *Limiter) SetRate(bytesPerSec int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if bytesPerSec <= 0 {
		l.rate = 0
		l.burst = 0
		l.tokens = 0
		return
	}
	l.rate = float64(bytesPerSec)
	// Burst of ~0.25s (min 64 KiB) keeps streaming smooth without huge spikes.
	l.burst = max(float64(bytesPerSec)*0.25, 64*1024)
	l.tokens = l.burst
	l.last = time.Now()
}

// WaitN blocks until n bytes are permitted or ctx is canceled.
func (l *Limiter) WaitN(ctx context.Context, n int) error {
	if n <= 0 {
		return nil
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		l.mu.Lock()
		if l.rate <= 0 {
			l.mu.Unlock()
			return nil
		}

		now := time.Now()
		if !l.last.IsZero() {
			elapsed := now.Sub(l.last).Seconds()
			if elapsed > 0 {
				l.tokens += elapsed * l.rate
				if l.tokens > l.burst {
					l.tokens = l.burst
				}
			}
		}
		l.last = now

		want := float64(n)
		if want > l.burst {
			want = l.burst
		}
		if l.tokens >= want {
			l.tokens -= want
			l.mu.Unlock()
			return nil
		}

		deficit := want - l.tokens
		waitDur := time.Duration((deficit / l.rate) * float64(time.Second))
		if waitDur < time.Millisecond {
			waitDur = time.Millisecond
		}
		l.mu.Unlock()

		timer := time.NewTimer(waitDur)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}
