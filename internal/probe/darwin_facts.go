package probe

import (
	"encoding/binary"
	"math"
	"regexp"
	"strings"
)

// darwinLoadavgSize is sizeof(struct loadavg) on 64-bit macOS: three 32-bit
// fixed-point averages, four bytes of padding, then the 64-bit scale.
const darwinLoadavgSize = 24

// darwinLoad1m decodes the vm.loadavg sysctl. Anything but a 64-bit
// little-endian struct loadavg with a positive scale reads as not measured,
// never as an idle machine.
func darwinLoad1m(raw []byte) *float64 {
	if len(raw) != darwinLoadavgSize {
		return nil
	}
	scale := int64(binary.LittleEndian.Uint64(raw[16:24]))
	if scale <= 0 {
		return nil
	}
	v := float64(binary.LittleEndian.Uint32(raw[0:4])) / float64(scale)
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return nil
	}
	return &v
}

// darwinMemoryBytes turns hw.memsize and kern.memorystatus_level (the share
// of memory the kernel counts as available, in percent, the figure that
// memory_pressure prints) into bytes. Both are measured or neither is, so a
// missing level never reads as no memory available.
func darwinMemoryBytes(total uint64, level uint32) (int64, int64) {
	if total == 0 || total > math.MaxInt64 || level > 100 {
		return 0, 0
	}
	available := total/100*uint64(level) + total%100*uint64(level)/100
	return int64(total), int64(available)
}

var darwinBootSessionUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// darwinBootID reads kern.bootsessionuuid, which macOS sets anew at each
// boot, in the lower-case form Linux uses for its boot_id.
func darwinBootID(value string) string {
	id := strings.ToLower(strings.TrimSpace(strings.TrimRight(value, "\x00")))
	if !darwinBootSessionUUID.MatchString(id) {
		return ""
	}
	return id
}
