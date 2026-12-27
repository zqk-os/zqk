package strutil

import (
	"math"
	"testing"
)

type byteSizeCase struct {
	name string
	got  string
	want string
}

func runByteSizeCases(t *testing.T, tests []byteSizeCase) {
	t.Helper()
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("got %q, want %q", tt.got, tt.want)
			}
		})
	}
}

func TestFormatBytesCompact(t *testing.T) {
	runByteSizeCases(t, []byteSizeCase{
		{"negative clamps to zero", FormatBytesCompact(-5), "0B"},
		{"zero", FormatBytesCompact(0), "0B"},
		{"below one KiB", FormatBytesCompact(1023), "1023B"},
		{"one KiB", FormatBytesCompact(1024), "1.0KiB"},
		{"fractional KiB", FormatBytesCompact(1536), "1.5KiB"},
		{"rounds up below ten", FormatBytesCompact(10239), "10.0KiB"},
		{"ten KiB drops decimals", FormatBytesCompact(10 * 1024), "10KiB"},
		{"MiB", FormatBytesCompact(5 * 1024 * 1024 / 2), "2.5MiB"},
		{"PiB", FormatBytesCompact(1 << 50), "1.0PiB"},
		{"beyond PiB stays PiB", FormatBytesCompact(1 << 60), "1024PiB"},
		{"max int64", FormatBytesCompact(math.MaxInt64), "8192PiB"},
	})
}

func TestFormatBytesIEC(t *testing.T) {
	runByteSizeCases(t, []byteSizeCase{
		{"negative clamps to zero", FormatBytesIEC(-1), "0 B"},
		{"bytes", FormatBytesIEC(512), "512 B"},
		{"one KiB", FormatBytesIEC(1024), "1.0 KiB"},
		{"fractional KiB", FormatBytesIEC(1536), "1.5 KiB"},
		{"MiB", FormatBytesIEC(3 * 1024 * 1024), "3.0 MiB"},
		{"GiB has two decimals", FormatBytesIEC(3 << 29), "1.50 GiB"},
		{"TiB", FormatBytesIEC(2 << 40), "2.00 TiB"},
		{"beyond TiB stays TiB", FormatBytesIEC(1 << 50), "1024.00 TiB"},
	})
}

func TestFormatBytesIECUpToGiB(t *testing.T) {
	runByteSizeCases(t, []byteSizeCase{
		{"zero", FormatBytesIECUpToGiB(0), "0 B"},
		{"below one KiB", FormatBytesIECUpToGiB(1023), "1023 B"},
		{"one KiB", FormatBytesIECUpToGiB(1024), "1.0 KiB"},
		{"MiB", FormatBytesIECUpToGiB(5 << 20), "5.0 MiB"},
		{"GiB", FormatBytesIECUpToGiB(2 << 30), "2.00 GiB"},
		{"TiB stays GiB", FormatBytesIECUpToGiB(1 << 40), "1024.00 GiB"},
		{"max uint64", FormatBytesIECUpToGiB(math.MaxUint64), "17179869184.00 GiB"},
	})
}

func TestFormatBytesIECUpToMiB(t *testing.T) {
	runByteSizeCases(t, []byteSizeCase{
		{"negative keeps sign", FormatBytesIECUpToMiB(-3), "-3 B"},
		{"bytes", FormatBytesIECUpToMiB(512), "512 B"},
		{"KiB has two decimals", FormatBytesIECUpToMiB(2048), "2.00 KiB"},
		{"fractional KiB", FormatBytesIECUpToMiB(1536), "1.50 KiB"},
		{"MiB", FormatBytesIECUpToMiB(7 << 19), "3.50 MiB"},
		{"GiB stays MiB", FormatBytesIECUpToMiB(1 << 30), "1024.00 MiB"},
	})
}

func TestFormatBytesGiB(t *testing.T) {
	runByteSizeCases(t, []byteSizeCase{
		{"zero", FormatBytesGiB(0), "0.00 GiB"},
		{"below one GiB", FormatBytesGiB(512 << 20), "0.50 GiB"},
		{"GiB", FormatBytesGiB(5 << 30), "5.00 GiB"},
		{"large", FormatBytesGiB(100 << 30), "100.00 GiB"},
	})
}

func TestFormatBytesJEDEC(t *testing.T) {
	runByteSizeCases(t, []byteSizeCase{
		{"negative keeps sign", FormatBytesJEDEC(-7), "-7 B"},
		{"bytes", FormatBytesJEDEC(500), "500 B"},
		{"below one KB", FormatBytesJEDEC(1023), "1023 B"},
		{"KB", FormatBytesJEDEC(2048), "2.00 KB"},
		{"MB", FormatBytesJEDEC(10 << 20), "10.00 MB"},
		{"GB", FormatBytesJEDEC(3 << 29), "1.50 GB"},
		{"EB", FormatBytesJEDEC(1 << 60), "1.00 EB"},
		{"max int64", FormatBytesJEDEC(math.MaxInt64), "8.00 EB"},
	})
}

func TestByteSizeFormat_Custom(t *testing.T) {
	kb := ByteUnit{Bytes: 1000, Symbol: "kB", Decimals: 1}
	runByteSizeCases(t, []byteSizeCase{
		{"zero value prints bare digits", ByteSizeFormat{}.Format(42), "42"},
		{"zero value keeps sign", ByteSizeFormat{}.Format(-42), "-42"},
		{"scale below smallest without units prints bytes", ByteSizeFormat{ScaleBelowSmallestUnit: true, ByteSymbol: "B"}.FormatUint(7), "7B"},
		{"decimal unit", ByteSizeFormat{Units: []ByteUnit{kb}, Separator: " "}.Format(1500), "1.5 kB"},
		{"scaled negative", ByteSizeFormat{Units: []ByteUnit{kb}, ScaleBelowSmallestUnit: true}.Format(-500), "-0.5kB"},
		{"clamped negative scales zero", ByteSizeFormat{Units: []ByteUnit{kb}, ScaleBelowSmallestUnit: true, ClampNegative: true}.Format(-500), "0.0kB"},
		{"whole at or above threshold", ByteSizeFormat{Units: []ByteUnit{kb}, WholeAtOrAbove: 100}.Format(250000), "250kB"},
		{"below whole threshold keeps decimals", ByteSizeFormat{Units: []ByteUnit{kb}, WholeAtOrAbove: 100}.Format(99000), "99.0kB"},
	})
}
