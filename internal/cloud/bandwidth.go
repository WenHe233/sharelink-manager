package cloud

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

const BandwidthBurst = 32 * 1024

// One bucket is shared by all active providers in a service. Updating its rate
// wakes every waiter so disabling a low limit takes effect immediately.
type BandwidthLimiter struct {
	mu         sync.Mutex
	rate       int64
	rateAtomic atomic.Int64
	tokens     float64
	last       time.Time
	changed    chan struct{}
	wake       chan struct{}
	waiters    int
	now        func() time.Time
}

func NewBandwidthLimiter(bytesPerSecond int64) *BandwidthLimiter {
	if bytesPerSecond < 0 {
		bytesPerSecond = 0
	}
	l := &BandwidthLimiter{
		rate:    bytesPerSecond,
		tokens:  BandwidthBurst,
		last:    time.Now(),
		changed: make(chan struct{}),
		wake:    make(chan struct{}, 1),
		now:     time.Now,
	}
	l.rateAtomic.Store(bytesPerSecond)
	return l
}

func (l *BandwidthLimiter) refill(now time.Time) {
	if now.After(l.last) {
		l.tokens = min(float64(BandwidthBurst), l.tokens+now.Sub(l.last).Seconds()*float64(l.rate))
		l.last = now
	}
}

func (l *BandwidthLimiter) Update(bytesPerSecond int64) {
	if bytesPerSecond < 0 {
		bytesPerSecond = 0
	}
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
	l.rateAtomic.Store(bytesPerSecond)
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
	if l.rateAtomic.Load() <= 0 {
		return nil
	}
	for {
		l.mu.Lock()
		if l.rate <= 0 {
			l.mu.Unlock()
			return nil
		}
		l.refill(l.now())
		if l.tokens >= float64(n) {
			l.tokens -= float64(n)
			l.mu.Unlock()
			return ctx.Err()
		}
		delay := max(time.Millisecond, time.Duration((float64(n)-l.tokens)/float64(l.rate)*float64(time.Second)))
		changed := l.changed
		wake := l.wake
		l.waiters++
		l.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			l.mu.Lock()
			l.waiters--
			l.mu.Unlock()
			return ctx.Err()
		case <-changed:
			timer.Stop()
		case <-wake:
			timer.Stop()
		case <-timer.C:
		}
		l.mu.Lock()
		l.waiters--
		l.mu.Unlock()
	}
}

func (l *BandwidthLimiter) refund(n int) {
	if l == nil || n <= 0 || l.rateAtomic.Load() <= 0 {
		return
	}
	l.mu.Lock()
	if l.rate <= 0 {
		l.mu.Unlock()
		return
	}
	l.tokens = min(float64(BandwidthBurst), l.tokens+float64(n))
	hasWaiters := l.waiters > 0
	wake := l.wake
	l.mu.Unlock()
	if hasWaiters && wake != nil {
		select {
		case wake <- struct{}{}:
		default:
		}
	}
}

func (l *BandwidthLimiter) readSize(maximum int) int {
	maximum = min(maximum, BandwidthBurst)
	if l == nil {
		return maximum
	}
	rate := l.rateAtomic.Load()
	if rate <= 0 {
		return maximum
	}
	// Aim for progress every quarter second even at low limits.
	return int(min(int64(maximum), max(int64(1), rate/4)))
}
