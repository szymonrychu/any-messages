package config

import "sync/atomic"

type Live struct{ p atomic.Pointer[Tenancy] }

func NewLive(t Tenancy) *Live {
	l := &Live{}
	l.p.Store(&t)
	return l
}

func (l *Live) Load() Tenancy { return *l.p.Load() }

func (l *Live) Store(t Tenancy) { l.p.Store(&t) }
