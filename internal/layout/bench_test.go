package layout

import (
	"strings"
	"testing"
)

func BenchmarkTruncateWidth_ASCII(b *testing.B) {
	s := strings.Repeat("hello world ", 100)
	b.ReportAllocs()
	for b.Loop() {
		TruncateWidth(s, 40)
	}
}

func BenchmarkTruncateWidth_CJK(b *testing.B) {
	s := strings.Repeat("サンプル製品の企画・製造・販売", 20)
	b.ReportAllocs()
	for b.Loop() {
		TruncateWidth(s, 40)
	}
}

func BenchmarkTruncateWidth_HugeCell(b *testing.B) {
	s := strings.Repeat("x", 500000)
	b.ReportAllocs()
	for b.Loop() {
		TruncateWidth(s, 40)
	}
}

func BenchmarkWidthCapped_HugeCell(b *testing.B) {
	s := strings.Repeat("x", 500000)
	b.ReportAllocs()
	for b.Loop() {
		WidthCapped(s, 40)
	}
}
