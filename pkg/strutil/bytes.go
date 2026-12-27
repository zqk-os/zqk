package strutil

import "strconv"

const (
	byteUnitStep uint64 = 1024
	bytesPerKiB         = byteUnitStep
	bytesPerMiB         = bytesPerKiB * byteUnitStep
	bytesPerGiB         = bytesPerMiB * byteUnitStep
	bytesPerTiB         = bytesPerGiB * byteUnitStep
	bytesPerPiB         = bytesPerTiB * byteUnitStep
	bytesPerEiB         = bytesPerPiB * byteUnitStep

	byteSymbol        = "B"
	byteSizeSeparator = " "
	floatFormatFixed  = 'f'
	floatBitSize      = 64
	decimalBase       = 10
	compactWholeAbove = 10
)

// ByteUnit is one scaled unit of a ByteSizeFormat.
type ByteUnit struct {
	// Bytes is the size of one unit in bytes.
	Bytes uint64
	// Symbol is printed after the scaled value, for example "MiB".
	Symbol string
	// Decimals is the number of digits printed after the decimal point.
	Decimals int
}

// ByteSizeFormat describes how a byte count is rendered for humans. A value is
// scaled by the largest unit it reaches; values below the smallest unit print
// as whole bytes followed by ByteSymbol.
//
// Example:
//
//	size := strutil.ByteSizeFormat{Units: units, ByteSymbol: "B", Separator: " "}.Format(n)
type ByteSizeFormat struct {
	// Units lists the scaled units in ascending order of Bytes.
	Units []ByteUnit
	// ByteSymbol is printed after whole byte counts.
	ByteSymbol string
	// Separator is printed between the number and its symbol.
	Separator string
	// ClampNegative renders negative counts as zero instead of printing the sign.
	ClampNegative bool
	// ScaleBelowSmallestUnit scales values below the smallest unit by that unit
	// instead of printing whole bytes.
	ScaleBelowSmallestUnit bool
	// WholeAtOrAbove, when positive, prints scaled values at or above it without decimals.
	WholeAtOrAbove float64
}

// Format renders the signed byte count n.
func (f ByteSizeFormat) Format(n int64) string {
	if n >= 0 {
		return f.FormatUint(uint64(n))
	}
	if f.ClampNegative {
		return f.FormatUint(0)
	}
	if f.ScaleBelowSmallestUnit && len(f.Units) > 0 {
		return f.scaled(float64(n), f.Units[0])
	}
	return f.whole(strconv.FormatInt(n, decimalBase))
}

// FormatUint renders the unsigned byte count n.
func (f ByteSizeFormat) FormatUint(n uint64) string {
	unit, ok := f.unitFor(n)
	if !ok {
		return f.whole(strconv.FormatUint(n, decimalBase))
	}
	return f.scaled(float64(n), unit)
}

func (f ByteSizeFormat) unitFor(n uint64) (ByteUnit, bool) {
	for i := len(f.Units) - 1; i >= 0; i-- {
		if n >= f.Units[i].Bytes {
			return f.Units[i], true
		}
	}
	if f.ScaleBelowSmallestUnit && len(f.Units) > 0 {
		return f.Units[0], true
	}
	return ByteUnit{}, false
}

func (f ByteSizeFormat) scaled(n float64, unit ByteUnit) string {
	value := n / float64(unit.Bytes)
	decimals := unit.Decimals
	if f.WholeAtOrAbove > 0 && value >= f.WholeAtOrAbove {
		decimals = 0
	}
	return strconv.FormatFloat(value, floatFormatFixed, decimals, floatBitSize) + f.Separator + unit.Symbol
}

func (f ByteSizeFormat) whole(digits string) string {
	return digits + f.Separator + f.ByteSymbol
}

var (
	compactBytes = ByteSizeFormat{
		Units: []ByteUnit{
			{Bytes: bytesPerKiB, Symbol: "KiB", Decimals: 1},
			{Bytes: bytesPerMiB, Symbol: "MiB", Decimals: 1},
			{Bytes: bytesPerGiB, Symbol: "GiB", Decimals: 1},
			{Bytes: bytesPerTiB, Symbol: "TiB", Decimals: 1},
			{Bytes: bytesPerPiB, Symbol: "PiB", Decimals: 1},
		},
		ByteSymbol:     byteSymbol,
		ClampNegative:  true,
		WholeAtOrAbove: compactWholeAbove,
	}
	iecToTiBBytes = ByteSizeFormat{
		Units: []ByteUnit{
			{Bytes: bytesPerKiB, Symbol: "KiB", Decimals: 1},
			{Bytes: bytesPerMiB, Symbol: "MiB", Decimals: 1},
			{Bytes: bytesPerGiB, Symbol: "GiB", Decimals: 2},
			{Bytes: bytesPerTiB, Symbol: "TiB", Decimals: 2},
		},
		ByteSymbol:    byteSymbol,
		Separator:     byteSizeSeparator,
		ClampNegative: true,
	}
	iecToGiBBytes = ByteSizeFormat{
		Units:      iecToTiBBytes.Units[:3],
		ByteSymbol: byteSymbol,
		Separator:  byteSizeSeparator,
	}
	iecToMiBBytes = ByteSizeFormat{
		Units: []ByteUnit{
			{Bytes: bytesPerKiB, Symbol: "KiB", Decimals: 2},
			{Bytes: bytesPerMiB, Symbol: "MiB", Decimals: 2},
		},
		ByteSymbol: byteSymbol,
		Separator:  byteSizeSeparator,
	}
	gibBytes = ByteSizeFormat{
		Units:                  []ByteUnit{{Bytes: bytesPerGiB, Symbol: "GiB", Decimals: 2}},
		Separator:              byteSizeSeparator,
		ScaleBelowSmallestUnit: true,
	}
	jedecBytes = ByteSizeFormat{
		Units: []ByteUnit{
			{Bytes: bytesPerKiB, Symbol: "KB", Decimals: 2},
			{Bytes: bytesPerMiB, Symbol: "MB", Decimals: 2},
			{Bytes: bytesPerGiB, Symbol: "GB", Decimals: 2},
			{Bytes: bytesPerTiB, Symbol: "TB", Decimals: 2},
			{Bytes: bytesPerPiB, Symbol: "PB", Decimals: 2},
			{Bytes: bytesPerEiB, Symbol: "EB", Decimals: 2},
		},
		ByteSymbol: byteSymbol,
		Separator:  byteSizeSeparator,
	}
)

// FormatBytesCompact renders n like du -h: binary units up to PiB with no space
// ("512B", "1.5KiB", "10KiB"), one decimal below 10 and none from 10 upward.
// Negative counts render as "0B".
func FormatBytesCompact(n int64) string {
	return compactBytes.Format(n)
}

// FormatBytesIEC renders n in binary units up to TiB with a space ("512 B",
// "1.5 KiB", "2.0 MiB", "3.25 GiB", "1.00 TiB"). Negative counts render as "0 B".
func FormatBytesIEC(n int64) string {
	return iecToTiBBytes.Format(n)
}

// FormatBytesIECUpToGiB renders n like FormatBytesIEC but stops at GiB, so a
// TiB-sized count renders as "1024.00 GiB".
func FormatBytesIECUpToGiB(n uint64) string {
	return iecToGiBBytes.FormatUint(n)
}

// FormatBytesIECUpToMiB renders n in binary units up to MiB with two decimals
// ("512 B", "2.00 KiB", "3.50 MiB"). Negative counts print their sign in bytes.
func FormatBytesIECUpToMiB(n int64) string {
	return iecToMiBBytes.Format(n)
}

// FormatBytesGiB renders n in GiB with two decimals whatever its size ("0.50 GiB").
func FormatBytesGiB(n uint64) string {
	return gibBytes.FormatUint(n)
}

// FormatBytesJEDEC renders n with binary multiples and JEDEC-style symbols up to
// EB with two decimals ("500 B", "2.00 KB", "1.50 GB"). Negative counts print
// their sign in bytes.
func FormatBytesJEDEC(n int64) string {
	return jedecBytes.Format(n)
}
