package sieve_test

import (
	"testing"

	"github.com/luminyra/sieve"
	"github.com/luminyra/sieve/internal/gen"
)

const benchFilter = `status = OPEN AND age >= 18 AND (name = "a*" OR tags:go) AND NOT labels.env = prod`

func BenchmarkCompile(b *testing.B) {
	s := newSchema(b, gen.Fields(), sieve.Limits{})
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.Compile(benchFilter); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkMatch(b *testing.B) {
	f := compile(b, newSchema(b, gen.Fields(), sieve.Limits{}), benchFilter)
	name, status, age := "abc", "OPEN", int64(20)
	labels := map[string]string{"env": "dev"}
	b.Run("lookup", func(b *testing.B) {
		b.ReportAllocs()
		lookup := func(field string) any {
			switch field {
			case "name":
				return name
			case "status":
				return status
			case "age":
				return age
			case "labels":
				return labels
			}
			return nil
		}
		for b.Loop() {
			if ok, err := f.Match(lookup); !ok || err != nil {
				b.Fatal(ok, err)
			}
		}
	})
	b.Run("struct", func(b *testing.B) {
		b.ReportAllocs()
		row := &gen.Row{Name: &name, Status: &status, Age: &age, Labels: labels}
		for b.Loop() {
			if ok, err := f.MatchValue(row); !ok || err != nil {
				b.Fatal(ok, err)
			}
		}
	})
}

func BenchmarkSQL(b *testing.B) {
	f := compile(b, newSchema(b, gen.Fields(), sieve.Limits{}), benchFilter)
	b.ReportAllocs()
	for b.Loop() {
		if _, _, err := f.SQL(sieve.Postgres); err != nil {
			b.Fatal(err)
		}
	}
}
