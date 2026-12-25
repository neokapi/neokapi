package schema

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// AssetsSpec says which media a push sends: the pictures, video and sound inside the
// files of a project, and the files that are one. It means something only for a
// project that is connected to a server, and is part of the recipe because the project
// decides it, not the server.
type AssetsSpec struct {
	// Enabled is false to send no media. Unset is true.
	Enabled *bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`

	// Exclude lists glob patterns of media that stay out. See Excludes.
	Exclude []string `yaml:"exclude,omitempty" json:"exclude,omitempty"`

	// MaxSize is the size of the largest medium that is sent, such as "100MB"
	// (ParseAssetSize).
	MaxSize string `yaml:"max_size,omitempty" json:"max_size,omitempty"`
}

// IsEnabled reports whether media is sent. Defaults to true when
// the spec or its Enabled field is unset.
func (a *AssetsSpec) IsEnabled() bool {
	if a == nil || a.Enabled == nil {
		return true
	}
	return *a.Enabled
}

// Excludes reports whether a medium stays out, by any of its names: its own, its
// place in the file that holds it, and the path of that file. A pattern without a
// slash is matched against the last part of each name, and any other against the whole
// of it. Letter case makes no difference, because PowerPoint writes image1.PNG and
// image2.png into one file.
func (a *AssetsSpec) Excludes(names ...string) bool {
	if a == nil {
		return false
	}
	for _, pattern := range a.Exclude {
		pattern = strings.ToLower(pattern)
		for _, name := range names {
			name = strings.ToLower(name)
			if !strings.Contains(pattern, "/") {
				name = name[strings.LastIndex(name, "/")+1:]
			}
			if ok, err := doublestar.Match(pattern, name); err == nil && ok {
				return true
			}
		}
	}
	return false
}

// Validate refuses a pattern that matches nothing and a size that is none. Either
// would send what the project keeps out.
func (a *AssetsSpec) Validate() error {
	if a == nil {
		return nil
	}
	for _, pattern := range a.Exclude {
		if pattern == "" || !doublestar.ValidatePattern(pattern) {
			return fmt.Errorf("exclude: %q is not a pattern. Write one like \"*.png\" or \"ppt/media/**\"", pattern)
		}
	}
	if a.MaxSize != "" {
		if _, err := ParseAssetSize(a.MaxSize); err != nil {
			return fmt.Errorf("max_size: %w", err)
		}
	}
	return nil
}

var (
	assetSizeRE = regexp.MustCompile(`^([0-9]+(?:\.[0-9]+)?)\s*([A-Za-z]*)$`)
	assetUnits  = map[string]float64{
		"": 1, "b": 1,
		"k": 1e3, "kb": 1e3, "m": 1e6, "mb": 1e6, "g": 1e9, "gb": 1e9,
		"kib": 1 << 10, "mib": 1 << 20, "gib": 1 << 30,
	}
)

// ParseAssetSize reads a size such as "100MB", "1.5 GB" or "2MiB", in bytes. A size
// without a unit is in bytes.
func ParseAssetSize(text string) (int64, error) {
	m := assetSizeRE.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil {
		return 0, fmt.Errorf("%q is not a size. Write one like \"5MB\"", text)
	}
	unit, ok := assetUnits[strings.ToLower(m[2])]
	if !ok {
		return 0, fmt.Errorf("%q is not a size. Write one like \"5MB\"", text)
	}
	n, err := strconv.ParseFloat(m[1], 64)
	if err != nil || n*unit > math.MaxInt64/2 {
		return 0, fmt.Errorf("%q is too large a size", text)
	}
	if n*unit < 1 {
		return 0, errors.New("nothing is that small. To send no media, set enabled: false")
	}
	return int64(n * unit), nil
}
