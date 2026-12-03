package extract

import (
	"encoding/hex"
	"errors"
	"testing"
	"time"
)

// benchID decodes from text like a UUID, so the benchmarks cover the
// encoding.TextUnmarshaler path without a third-party dependency.
type benchID [16]byte

func (id *benchID) UnmarshalText(b []byte) error {
	if len(b) != 32 {
		return errors.New("bad id")
	}
	_, err := hex.Decode(id[:], b)
	return err
}

type benchPage struct {
	Skip int64 `query:"skip"`
	Take int64 `query:"take"`
}

type benchSearch struct {
	benchPage

	Username    string     `query:"username"`
	Collections []benchID  `query:"collections"`
	Search      string     `query:"search"`
	OrderBy     string     `query:"orderBy"`
	Direction   string     `query:"direction"`
	Tags        []string   `query:"tags"`
	Archived    *bool      `query:"archived"`
	Since       *time.Time `query:"since"`
	TotalTime   string     `query:"totalTime"`
	Rating      string     `query:"averageRating"`
}

type benchUntagged struct {
	StartTime  *time.Time
	EndTime    *time.Time
	MetricName string
}

const (
	benchID1 = "0123456789abcdef0123456789abcdef"
	benchID2 = "fedcba9876543210fedcba9876543210"
)

func benchQuery[T any](b *testing.B, rawQuery string) {
	b.Helper()
	r := queryRequest(rawQuery)

	if _, err := Query[T](r); err != nil {
		b.Fatalf("unexpected error: %v", err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Query[T](r); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkQuery_Page(b *testing.B) {
	benchQuery[benchPage](b, "skip=20&take=50")
}

func BenchmarkQuery_Search(b *testing.B) {
	benchQuery[benchSearch](b, "skip=0&take=30&search=chicken+soup&orderBy=name&direction=asc"+
		"&tags=dinner&tags=quick&collections="+benchID1+"&collections="+benchID2+
		"&archived=false&since=2026-01-02T03:04:05Z")
}

func BenchmarkQuery_Untagged(b *testing.B) {
	benchQuery[benchUntagged](b, "startTime=2026-01-02T03:04:05Z&endTime=2026-02-02T03:04:05Z")
}

func BenchmarkQuery_Empty(b *testing.B) {
	benchQuery[benchSearch](b, "")
}

func BenchmarkQuery_ParseError(b *testing.B) {
	r := queryRequest("skip=x&take=y&archived=maybe&collections=nope")

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Query[benchSearch](r); err == nil {
			b.Fatal("want an error")
		}
	}
}

type benchSep struct {
	Status []string `query:"status,sep=,"`
	IDs    []int64  `query:"ids,sep=,"`
}

func BenchmarkQuery_Sep(b *testing.B) {
	benchQuery[benchSep](b, "status=open,closed,archived&ids=1,2,3,4&status=draft")
}
