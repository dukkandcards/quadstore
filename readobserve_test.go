package quadstore

import (
	"context"
	"sync"
	"testing"
)

type ctxKey struct{}

// recorder keeps every read reported to it.
type recorder struct {
	mu    sync.Mutex
	reads []Read
	tags  []any
}

func (r *recorder) observe(ctx context.Context, rd Read) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.reads = append(r.reads, rd)
	r.tags = append(r.tags, ctx.Value(ctxKey{}))
}

func (r *recorder) take() []Read {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.reads
	r.reads, r.tags = nil, nil
	return out
}

// reader is what both stores' readers offer.
type reader interface {
	Find(context.Context, Pattern) func(func(Quad, error) bool)
	Count(context.Context, Pattern) (int64, error)
}

type sqliteReader struct{ *Reader }

func (r sqliteReader) Find(ctx context.Context, p Pattern) func(func(Quad, error) bool) {
	return r.Reader.Find(ctx, p)
}

type pebbleReader struct{ *PebbleReader }

func (r pebbleReader) Find(ctx context.Context, p Pattern) func(func(Quad, error) bool) {
	return r.PebbleReader.Find(ctx, p)
}

var observedQuads = []Quad{
	{Subject: "doc:1", Predicate: "says", Object: "a"},
	{Subject: "doc:1", Predicate: "says", Object: "b"},
	{Subject: "doc:2", Predicate: "says", Object: "c"},
}

// EVERY READ IS REPORTED, AS THE CALLER TOOK IT: a whole Find with its quads, a
// Find stopped at the first match as incomplete with what it saw, a Find nobody
// iterated not at all, a Count with its number, the context passed through, and a
// reader made before the observer was set reporting too. With no observer set,
// nothing is reported.
func checkObserved(t *testing.T, r reader, observe func(ReadObserver)) {
	t.Helper()
	ctx := context.WithValue(context.Background(), ctxKey{}, "slot-7")
	rec := &recorder{}
	observe(rec.observe)

	for range r.Find(ctx, Pattern{Predicate: "says"}) {
	}
	for range r.Find(ctx, Pattern{Subject: "doc:1"}) {
		break
	}
	_ = r.Find(ctx, Pattern{Subject: "doc:2"}) // never iterated
	if _, err := r.Count(ctx, Pattern{Subject: "doc:1"}); err != nil {
		t.Fatal(err)
	}
	tags := append([]any(nil), rec.tags...)
	got := rec.take()
	if len(got) != 3 {
		t.Fatalf("reported %d read(s), want 3 (a whole Find, a stopped Find, a Count): %+v", len(got), got)
	}
	if !got[0].Complete || len(got[0].Quads) != 3 || got[0].Pattern.Predicate != "says" {
		t.Errorf("whole Find: %+v", got[0])
	}
	if got[1].Complete || len(got[1].Quads) != 1 {
		t.Errorf("a Find stopped at its first match must be incomplete with one quad: %+v", got[1])
	}
	if !got[2].Count || got[2].N != 2 || !got[2].Complete || len(got[2].Quads) != 0 {
		t.Errorf("Count: %+v", got[2])
	}
	for i, tag := range tags {
		if tag != "slot-7" {
			t.Errorf("read %d lost its context: %v", i, tag)
		}
	}

	observe(nil)
	for range r.Find(ctx, Pattern{Predicate: "says"}) {
	}
	if _, err := r.Count(ctx, Pattern{}); err != nil {
		t.Fatal(err)
	}
	if n := len(rec.take()); n != 0 {
		t.Errorf("with no observer, %d read(s) were reported", n)
	}
}

func TestObserveReadsReportsEveryReadOfTheSQLiteStore(t *testing.T) {
	s := tempStore(t)
	if err := s.AddBatch(observedQuads); err != nil {
		t.Fatal(err)
	}
	r := s.Reader() // made before the observer is set
	checkObserved(t, sqliteReader{r}, s.ObserveReads)
}

func TestObserveReadsReportsEveryReadOfThePebbleStore(t *testing.T) {
	s := tempPebbleStoreT(t)
	ctx := context.Background()
	w, err := s.Writer(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Commit(ctx, Batch{Label: "source:test", Adds: observedQuads,
		Metadata: map[string]string{MetaActor: "test", MetaSource: "unit"}}); err != nil {
		t.Fatal(err)
	}
	w.Close()
	r := s.Reader() // made before the observer is set
	checkObserved(t, pebbleReader{r}, s.ObserveReads)
}

// Reads from many goroutines report to one observer, and setting it while they
// read is safe (run with -race).
func TestObserveReadsIsSafeAcrossGoroutines(t *testing.T) {
	s := tempStore(t)
	if err := s.AddBatch(observedQuads); err != nil {
		t.Fatal(err)
	}
	rec := &recorder{}
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := s.Reader()
			for i := 0; i < 20; i++ {
				for range r.Find(context.Background(), Pattern{Predicate: "says"}) {
				}
			}
		}()
	}
	s.ObserveReads(rec.observe)
	wg.Wait()
	s.ObserveReads(nil)
	if n := len(rec.take()); n > 160 {
		t.Fatalf("%d reads reported, more than were made (160)", n)
	}
}
