package quadstore

import (
	"context"
	"iter"
	"sync/atomic"
)

// # A STORE CAN SAY WHAT WAS READ FROM IT
//
// A caller that records what an output rested on (an output record: every fact a
// generator read, with the version it read) needs every read the generator made,
// and a generator reads a store from many places. ObserveReads sets one function
// that every Reader of the store reports to: each Find and Count, its pattern, and
// what it returned. One place, so a read cannot go around it.
//
// What is reported is what the caller took:
//   - a Find is reported once its iteration ends, with the quads it yielded, in
//     order, and Complete when the caller took the whole answer; a caller that
//     stops early (the first match) is reported with what it saw and Complete
//     false, because the answer it acted on is the part it saw;
//   - a Find nobody iterates read nothing and is not reported;
//   - an error ends the read and is reported with it;
//   - a Count is reported with its number.
//
// The context the read was made with is passed through, so a caller can attribute
// each read to whatever it was computing (a slot of an output) by a context value.
// The function is called from the reading goroutine, so it must be safe to call
// concurrently. With no function set nothing is collected and reads are as before.

// Read is one read of a store.
type Read struct {
	Pattern Pattern
	// Count is true for a Count, which returns N and no quads.
	Count bool
	N     int64
	// Quads are what a Find yielded, in order.
	Quads []Quad
	// Complete is true when the caller took the whole answer.
	Complete bool
	Err      error
}

// ReadObserver is told of every read of a store.
type ReadObserver func(ctx context.Context, r Read)

// observerSlot holds a store's observer, set and read without a lock.
type observerSlot struct{ p atomic.Pointer[ReadObserver] }

func (o *observerSlot) set(f ReadObserver) {
	var ptr *ReadObserver
	if f != nil {
		ptr = &f
	}
	o.p.Store(ptr)
}

func (o *observerSlot) get() ReadObserver {
	var f ReadObserver
	if p := o.p.Load(); p != nil {
		f = *p
	}
	return f
}

// ObserveReads sets the function every Reader of this store reports its reads to;
// nil stops the reporting.
func (s *Store) ObserveReads(f ReadObserver) { s.observe.set(f) }

// ObserveReads sets the function every PebbleReader of this store reports its
// reads to; nil stops the reporting.
func (s *PebbleStore) ObserveReads(f ReadObserver) { s.observe.set(f) }

// observeFind reports a Find's read to f once its iteration ends. With f nil it
// is seq itself.
func observeFind(ctx context.Context, f ReadObserver, p Pattern, seq iter.Seq2[Quad, error]) iter.Seq2[Quad, error] {
	if f == nil {
		return seq
	}
	return func(yield func(Quad, error) bool) {
		rd := Read{Pattern: p, Complete: true}
		for q, err := range seq {
			if err != nil {
				rd.Err, rd.Complete = err, false
			} else {
				rd.Quads = append(rd.Quads, q)
			}
			if !yield(q, err) || err != nil {
				// The caller stopped, or the read failed: what it saw is not the
				// whole answer.
				rd.Complete = false
				break
			}
		}
		f(ctx, rd)
	}
}

// observeCount reports a Count's read to f, when set.
func observeCount(ctx context.Context, f ReadObserver, p Pattern, n int64, err error) {
	if f != nil {
		f(ctx, Read{Pattern: p, Count: true, N: n, Complete: err == nil, Err: err})
	}
}
