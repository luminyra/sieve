package sieve_test

import (
	"math/rand/v2"
	"testing"

	"github.com/luminyra/sieve"
	"github.com/luminyra/sieve/internal/gen"
)

// TestReference compares matching with the reference evaluation of random
// filters over random rows.
func TestReference(t *testing.T) {
	schema, err := sieve.New(sieve.Config{Fields: gen.Fields(), Limits: sieve.Limits{Terms: 500, Wildcards: 50}})
	if err != nil {
		t.Fatal(err)
	}
	r := rand.New(rand.NewPCG(1, 2))
	rows := make([]gen.Row, 100)
	for i := range rows {
		rows[i] = gen.NewRow(r, i)
	}
	matched := 0
	for range 5000 {
		e := gen.NewExpr(r, r.IntN(4))
		f, err := schema.Compile(e.Text)
		if err != nil {
			t.Fatalf("Compile(%q): %v", e.Text, err)
		}
		again, err := schema.Compile(f.String())
		if err != nil {
			t.Fatalf("Compile(String()) of %q: %v", e.Text, err)
		}
		if again.String() != f.String() {
			t.Fatalf("String of %q: %q, then %q", e.Text, f, again)
		}
		for i := range rows {
			want := e.Match(&rows[i])
			for _, f := range []*sieve.Filter{f, again} {
				if got, err := f.MatchValue(&rows[i]); err != nil || got != want {
					t.Fatalf("%q on %+v: got %t, %v, want %t", e.Text, rows[i], got, err, want)
				}
			}
			if want {
				matched++
			}
		}
	}
	if matched < 50000 || matched > 450000 {
		t.Errorf("%d of 500000 matches: the filters say too little", matched)
	}
}
