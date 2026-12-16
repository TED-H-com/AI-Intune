package probe

import (
	"encoding/binary"
	"math"
	"testing"
)

func darwinLoadavg(l1, l5, l15 uint32, scale int64) []byte {
	raw := make([]byte, darwinLoadavgSize)
	binary.LittleEndian.PutUint32(raw[0:], l1)
	binary.LittleEndian.PutUint32(raw[4:], l5)
	binary.LittleEndian.PutUint32(raw[8:], l15)
	binary.LittleEndian.PutUint64(raw[16:], uint64(scale))
	return raw
}

func TestDarwinLoadAverageReadsTheFirstAverage(t *testing.T) {
	// macOS uses FSCALE 2048: 1.25 is stored as 2560.
	got := darwinLoad1m(darwinLoadavg(2560, 5120, 7680, 2048))
	if got == nil || *got != 1.25 {
		t.Fatalf("load = %v, want 1.25", got)
	}
	idle := darwinLoad1m(darwinLoadavg(0, 0, 0, 2048))
	if idle == nil || *idle != 0 {
		t.Fatalf("a measured idle machine read as %v, want 0", idle)
	}
}

func TestDarwinLoadAverageThatCannotBeReadIsNotAZeroLoad(t *testing.T) {
	for name, raw := range map[string][]byte{
		"empty":        nil,
		"32-bit shape": darwinLoadavg(2560, 0, 0, 2048)[:16],
		"longer":       append(darwinLoadavg(2560, 0, 0, 2048), 0),
		"zero scale":   darwinLoadavg(2560, 0, 0, 0),
		"minus scale":  darwinLoadavg(2560, 0, 0, -2048),
	} {
		if got := darwinLoad1m(raw); got != nil {
			t.Errorf("%s: load = %v, want not measured", name, *got)
		}
	}
}

func TestDarwinMemoryUsesTheKernelsAvailableShare(t *testing.T) {
	const gib = 1 << 30
	total, available := darwinMemoryBytes(16*gib, 37)
	if total != 16*gib || available != 16*gib*37/100 {
		t.Fatalf("memory = %d, %d; want %d, %d", total, available, int64(16*gib), int64(16*gib*37/100))
	}
	// Exact for totals that are not a multiple of 100.
	if _, got := darwinMemoryBytes(199, 50); got != 99 {
		t.Fatalf("available of 199 bytes at 50%% = %d, want 99", got)
	}
	if total, available := darwinMemoryBytes(8*gib, 100); total != available {
		t.Fatalf("a fully available machine read %d of %d", available, total)
	}
	for name, c := range map[string]struct {
		total uint64
		level uint32
	}{
		"no total":       {0, 40},
		"level over 100": {8 * gib, 101},
		"total too big":  {math.MaxUint64, 40},
	} {
		if total, available := darwinMemoryBytes(c.total, c.level); total != 0 || available != 0 {
			t.Errorf("%s: memory = %d, %d; want neither measured", name, total, available)
		}
	}
}

func TestDarwinBootIDIsTheBootSessionUUID(t *testing.T) {
	if got := darwinBootID("5F3C2B1A-9D8E-4C7B-A6F5-0E1D2C3B4A59\x00"); got != "5f3c2b1a-9d8e-4c7b-a6f5-0e1d2c3b4a59" {
		t.Fatalf("boot id = %q", got)
	}
	for _, value := range []string{"", "not-a-uuid", "5F3C2B1A9D8E4C7BA6F50E1D2C3B4A59", "5F3C2B1A-9D8E-4C7B-A6F5-0E1D2C3B4A59 extra"} {
		if got := darwinBootID(value); got != "" {
			t.Errorf("boot id from %q = %q, want empty", value, got)
		}
	}
}
