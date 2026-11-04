package cloud

import (
	"context"
	"errors"
	"sync"
	"time"
)

const BandwidthBurst = 32 * 1024

// One bucket is shared by all active providers in a service. Updating its rate
// wakes every waiter so disabling a low limit takes effect immediately.
type BandwidthLimiter struct {
	mu      sync.Mutex
	rate    int64
	tokens  float64
	last    time.Time
	changed chan struct{}
	now     func() time.Time
}

func NewBandwidthLimiter(bytesPerSecond int64) *BandwidthLimiter {
	return &BandwidthLimiter{rate: bytesPerSecond, tokens: BandwidthBurst, last: time.Now(), changed: make(chan struct{}), now: time.Now}
}

func (l *BandwidthLimiter) refill(now time.Time) {
	if now.After(l.last) {
		l.tokens = min(float64(BandwidthBurst), l.tokens+now.Sub(l.last).Seconds()*float64(l.rate))
		l.last = now
	}
}

func (l *BandwidthLimiter) Update(bytesPerSecond int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.refill(l.now())
	if l.rate == bytesPerSecond {
		return
	}
	if l.rate == 0 {
		l.tokens = BandwidthBurst
	}
	l.rate = bytesPerSecond
	close(l.changed)
	l.changed = make(chan struct{})
}

func (l *BandwidthLimiter) WaitN(ctx context.Context, n int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if l == nil || n == 0 {
		return nil
	}
	if n < 0 || n > BandwidthBurst {
		return errors.New("下载读取块大小无效")
	}
	for {
		l.mu.Lock()
		l.refill(l.now())
		if l.rate == 0 {
			l.mu.Unlock()
			return nil
		}
		if l.tokens >= float64(n) {
			l.tokens -= float64(n)
			l.mu.Unlock()
			return ctx.Err()
		}
		delay := max(time.Millisecond, time.Duration((float64(n)-l.tokens)/float64(l.rate)*float64(time.Second)))
		changed := l.changed
		l.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-changed:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (l *BandwidthLimiter) refund(n int) {
	if l == nil || n <= 0 {
		return
	}
	l.mu.Lock()
	l.tokens = min(float64(BandwidthBurst), l.tokens+float64(n))
	close(l.changed)
	l.changed = make(chan struct{})
	l.mu.Unlock()
}

func (l *BandwidthLimiter) readSize(maximum int) int {
	maximum = min(maximum, BandwidthBurst)
	if l == nil {
		return maximum
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.rate == 0 {
		return maximum
	}
	// Aim for progress every quarter second even at low limits.
	return int(min(int64(maximum), max(int64(1), l.rate/4)))
}
