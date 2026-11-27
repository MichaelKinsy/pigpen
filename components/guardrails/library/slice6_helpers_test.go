package guardrails

import (
	"context"
	"sync"
)

// Test doubles for the event bus, the widget surface and the session recorder.

// fakeBus is a synchronous in-process EventBus: listeners run in registration
// order and an emit finishes before it returns, as the host's does.
type fakeBus struct {
	mu       sync.Mutex
	handlers map[string][]func(any)
	payloads map[string]any
	emitted  []string
}

func newFakeBus() *fakeBus {
	return &fakeBus{handlers: map[string][]func(any){}, payloads: map[string]any{}}
}

func (b *fakeBus) On(channel string, handler func(data any)) func() {
	b.mu.Lock()
	b.handlers[channel] = append(b.handlers[channel], handler)
	index := len(b.handlers[channel]) - 1
	b.mu.Unlock()
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		list := b.handlers[channel]
		if index < len(list) {
			b.handlers[channel] = append(append([]func(any){}, list[:index]...), list[index+1:]...)
		}
	}
}

func (b *fakeBus) Emit(channel string, data any) {
	b.mu.Lock()
	b.payloads[channel] = data
	b.emitted = append(b.emitted, channel)
	handlers := append([]func(any){}, b.handlers[channel]...)
	b.mu.Unlock()
	for _, handler := range handlers {
		handler(data)
	}
}

func (b *fakeBus) lastPayload(channel string) (any, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	payload, ok := b.payloads[channel]
	return payload, ok
}

// fakeWidgetUI records the widget pushes and can be made to throw.
type fakeWidgetUI struct {
	mu    sync.Mutex
	calls [][2]any
	Fail  bool
}

func newFakeWidgetUI() *fakeWidgetUI { return &fakeWidgetUI{} }

func (u *fakeWidgetUI) SetWidget(key string, lines []string) {
	if u.Fail {
		panic("stale")
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	var content any
	if lines != nil {
		content = lines
	}
	u.calls = append(u.calls, [2]any{key, content})
}

func (u *fakeWidgetUI) Count() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.calls)
}

func (u *fakeWidgetUI) First() (string, []string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.at(0)
}

func (u *fakeWidgetUI) Last() (string, []string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.at(len(u.calls) - 1)
}

func (u *fakeWidgetUI) at(index int) (string, []string) {
	if index < 0 || index >= len(u.calls) {
		return "", nil
	}
	key, _ := u.calls[index][0].(string)
	lines, _ := u.calls[index][1].([]string)
	return key, lines
}

// fakePi is a session recorder: the entries it appended and the bus it emits on.
type fakePi struct {
	Bus     *fakeBus
	Entries []fakeEntry
	mu      sync.Mutex
}

type fakeEntry struct {
	Type string
	Data any
}

func newFakePi() *fakePi { return &fakePi{Bus: newFakeBus()} }

func (p *fakePi) AppendEntry(customType string, data any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.Entries = append(p.Entries, fakeEntry{Type: customType, Data: data})
	return nil
}

func (p *fakePi) Events() EventBus { return p.Bus }

// contextWithCancel is a cancellable context for the abort twin.
func contextWithCancel() (context.Context, context.CancelFunc) {
	return context.WithCancel(context.Background())
}
