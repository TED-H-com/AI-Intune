package qr

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The golden grids in testdata come from another encoder, the Python qrcode
// package, with the same text, version and mask. Matching them module for
// module checks the data stream, Reed-Solomon blocks, placement, masks and
// the format and version information.
func TestEncodeMatchesAnotherEncoder(t *testing.T) {
	files, err := filepath.Glob("testdata/*.txt")
	if err != nil || len(files) == 0 {
		t.Fatalf("no golden files: %v", err)
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			text, version, mask, want := readGolden(t, file)
			got, err := encode([]byte(text), mask)
			if err != nil {
				t.Fatal(err)
			}
			if got.Version != version || got.Mask != mask || got.Size != len(want) {
				t.Fatalf("version %d mask %d size %d, want %d, %d, %d", got.Version, got.Mask, got.Size, version, mask, len(want))
			}
			for y, row := range want {
				for x, c := range row {
					if got.Dark(x, y) != (c == '1') {
						t.Fatalf("module (%d, %d) differs", x, y)
					}
				}
			}
		})
	}
}

func readGolden(t *testing.T, file string) (text string, version, mask int, rows []string) {
	t.Helper()
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 64*1024), 64*1024)
	for s.Scan() {
		line := s.Text()
		switch {
		case strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "text "):
			text = strings.TrimPrefix(line, "text ")
		case strings.HasPrefix(line, "version "):
			version, _ = strconv.Atoi(strings.TrimPrefix(line, "version "))
		case strings.HasPrefix(line, "mask "):
			mask, _ = strconv.Atoi(strings.TrimPrefix(line, "mask "))
		default:
			rows = append(rows, line)
		}
	}
	if err := s.Err(); err != nil {
		t.Fatal(err)
	}
	return text, version, mask, rows
}

func TestEncodePicksTheSmallestVersionAndTheLowestPenaltyMask(t *testing.T) {
	for _, tc := range []struct {
		length, version int
	}{{14, 1}, {15, 2}, {180, 9}, {181, 10}, {2331, 40}} {
		c, err := Encode(strings.Repeat("a", tc.length))
		if err != nil {
			t.Fatal(err)
		}
		if c.Version != tc.version || c.Size != 17+4*tc.version {
			t.Fatalf("%d bytes: version %d size %d, want version %d", tc.length, c.Version, c.Size, tc.version)
		}
		chosen := penalty(c.modules, c.Size)
		for mask := 0; mask < 8; mask++ {
			other, err := encode([]byte(strings.Repeat("a", tc.length)), mask)
			if err != nil {
				t.Fatal(err)
			}
			if p := penalty(other.modules, other.Size); p < chosen {
				t.Fatalf("%d bytes: mask %d scores %d, below the chosen mask %d at %d", tc.length, mask, p, c.Mask, chosen)
			}
		}
	}
}

func TestEncodeRefusesTextOverVersion40(t *testing.T) {
	if _, err := Encode(strings.Repeat("a", 2332)); !errors.Is(err, ErrTooLong) {
		t.Fatalf("err = %v, want ErrTooLong", err)
	}
}

func TestSVGDrawsEveryDarkModuleInsideAQuietZone(t *testing.T) {
	c, err := Encode("A")
	if err != nil {
		t.Fatal(err)
	}
	svg := c.SVG(4, `Code for "you" & <me>`)
	for _, want := range []string{
		`viewBox="0 0 29 29"`, `width="116" height="116"`, `role="img"`,
		`aria-label="Code for &quot;you&quot; &amp; &lt;me&gt;"`,
		`<rect width="29" height="29" fill="#fff"/>`,
		// The top-left finder's first row is seven dark modules at (4, 4).
		`M4 4h7v1h-7z`,
	} {
		if !strings.Contains(svg, want) {
			t.Fatalf("SVG lacks %q:\n%s", want, svg)
		}
	}
	dark := 0
	for y := 0; y < c.Size; y++ {
		for x := 0; x < c.Size; x++ {
			if c.Dark(x, y) {
				dark++
			}
		}
	}
	drawn := 0
	d := svg[strings.Index(svg, ` d="`)+4:]
	d = d[:strings.Index(d, `"`)]
	for _, run := range strings.Split(d, "M")[1:] {
		h := strings.Index(run, "h")
		v := strings.Index(run, "v")
		n, err := strconv.Atoi(run[h+1 : v])
		if err != nil {
			t.Fatalf("bad run %q", run)
		}
		drawn += n
	}
	if drawn != dark {
		t.Fatalf("SVG draws %d modules, code has %d dark", drawn, dark)
	}
}
