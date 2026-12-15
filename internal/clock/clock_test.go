package clock

import (
	"sync"
	"testing"
	"time"
)

func TestRealNowIsUTCAndCurrent(t *testing.T) {
	before := time.Now().Add(-time.Second)
	got := Real{}.Now()
	after := time.Now().Add(time.Second)

	if got.Location() != time.UTC {
		t.Errorf("location = %v, want UTC", got.Location())
	}
	if got.Before(before) || got.After(after) {
		t.Errorf("Now() = %v, want within [%v, %v]", got, before, after)
	}
}

func TestFake(t *testing.T) {
	start := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name string
		do   func(f *Fake)
		want time.Time
	}{
		{"initial", func(*Fake) {}, start},
		{"advance", func(f *Fake) { f.Advance(90 * time.Minute) }, start.Add(90 * time.Minute)},
		{"advance twice", func(f *Fake) { f.Advance(time.Second); f.Advance(time.Second) }, start.Add(2 * time.Second)},
		{"advance negative", func(f *Fake) { f.Advance(-time.Hour) }, start.Add(-time.Hour)},
		{"set", func(f *Fake) { f.Set(start.AddDate(1, 0, 0)) }, start.AddDate(1, 0, 0)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := NewFake(start)
			tt.do(f)
			if got := f.Now(); !got.Equal(tt.want) {
				t.Errorf("Now() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestFakeConvertsToUTC(t *testing.T) {
	zone := time.FixedZone("UTC+3", 3*60*60)
	local := time.Date(2026, 12, 15, 13, 0, 0, 0, zone)

	f := NewFake(local)
	if got := f.Now(); got.Location() != time.UTC || !got.Equal(local) {
		t.Errorf("NewFake: Now() = %v, want %v in UTC", got, local)
	}

	f.Set(local.Add(time.Hour))
	if got := f.Now(); got.Location() != time.UTC || !got.Equal(local.Add(time.Hour)) {
		t.Errorf("Set: Now() = %v, want %v in UTC", got, local.Add(time.Hour))
	}
}

func TestFakeConcurrentUse(t *testing.T) {
	f := NewFake(time.Unix(0, 0))
	var wg sync.WaitGroup
	for range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			f.Advance(time.Millisecond)
			_ = f.Now() // value is irrelevant: the test only exercises locking
		}()
	}
	wg.Wait()

	if got, want := f.Now(), time.Unix(0, 0).Add(100*time.Millisecond); !got.Equal(want) {
		t.Errorf("Now() = %v, want %v", got, want)
	}
}
