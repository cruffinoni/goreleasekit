package semver_test

import (
	"errors"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/cruffinoni/goreleasekit/semver"
)

func parse(t *testing.T, s string) semver.Version {
	t.Helper()

	v, err := semver.Parse(s)
	if err != nil {
		t.Fatalf("Parse(%q) error = %v", s, err)
	}
	return v
}

func TestParseValid(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in         string
		wantString string
		wantPre    string
	}{
		{in: "1.2.3", wantString: "1.2.3"},
		{in: "v1.2.3", wantString: "1.2.3"},
		{in: " v1.2.3\n", wantString: "1.2.3"},
		{in: "v0.0.0", wantString: "0.0.0"},
		{in: "v10.20.30", wantString: "10.20.30"},
		{in: "v1.2.3-alpha.1", wantString: "1.2.3-alpha.1", wantPre: "alpha.1"},
		{in: "1.2.3-beta.1", wantString: "1.2.3-beta.1", wantPre: "beta.1"},
		{in: "v1.2.3-rc.1", wantString: "1.2.3-rc.1", wantPre: "rc.1"},
		{in: "v1.0.0-0.3.7", wantString: "1.0.0-0.3.7", wantPre: "0.3.7"},
		{in: "v1.0.0-x.7.z.92", wantString: "1.0.0-x.7.z.92", wantPre: "x.7.z.92"},
		{in: "v1.0.0-x-y-z.--", wantString: "1.0.0-x-y-z.--", wantPre: "x-y-z.--"},
		{in: "v1.0.0-0alpha", wantString: "1.0.0-0alpha", wantPre: "0alpha"},
		{in: "v18446744073709551615.0.0", wantString: "18446744073709551615.0.0"},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			t.Parallel()

			v, err := semver.Parse(tt.in)
			if err != nil {
				t.Fatalf("Parse(%q) error = %v", tt.in, err)
			}
			if got := v.String(); got != tt.wantString {
				t.Errorf("String() = %q, want %q", got, tt.wantString)
			}
			if got := v.Tag(); got != "v"+tt.wantString {
				t.Errorf("Tag() = %q, want %q", got, "v"+tt.wantString)
			}
			if got := v.Prerelease(); got != tt.wantPre {
				t.Errorf("Prerelease() = %q, want %q", got, tt.wantPre)
			}
			if got := v.IsPrerelease(); got != (tt.wantPre != "") {
				t.Errorf("IsPrerelease() = %v", got)
			}
		})
	}
}

func TestParseInvalid(t *testing.T) {
	t.Parallel()

	inputs := []string{
		"",
		"v",
		"1",
		"1.2",
		"v1.2",
		"1.2.3.4",
		"V1.2.3",
		"vv1.2.3",
		"01.2.3",
		"1.02.3",
		"1.2.03",
		"1.2.3-",
		"1.2.3-01",
		"1.2.3-rc..1",
		"1.2.3-rc.",
		"1.2.3-.rc",
		"1.2.3-rc_1",
		"1.2.3+build",
		"1.2.3-rc.1+build.5",
		"1.2.3 extra",
		"-1.2.3",
		"1.2.-3",
		"18446744073709551616.0.0",
		"1.2.3-ü",
		"v1.2.3\x00",
	}
	for _, in := range inputs {
		t.Run(in, func(t *testing.T) {
			t.Parallel()

			if _, err := semver.Parse(in); !errors.Is(err, semver.ErrInvalid) {
				t.Fatalf("Parse(%q) error = %v, want ErrInvalid", in, err)
			}
			if semver.Valid(in) {
				t.Fatalf("Valid(%q) = true", in)
			}
		})
	}
}

func TestParseTag(t *testing.T) {
	t.Parallel()

	if _, err := semver.ParseTag("v1.2.3-rc.1"); err != nil {
		t.Fatalf("ParseTag(v1.2.3-rc.1) error = %v", err)
	}
	for _, tag := range []string{"1.2.3", " v1.2.3", "v1.2.3 ", "v1.2.3+meta", "release-1.2.3"} {
		if _, err := semver.ParseTag(tag); !errors.Is(err, semver.ErrInvalid) {
			t.Errorf("ParseTag(%q) error = %v, want ErrInvalid", tag, err)
		}
	}
}

func TestNormalize(t *testing.T) {
	t.Parallel()

	got, err := semver.Normalize("1.2.3-rc.1")
	if err != nil || got != "v1.2.3-rc.1" {
		t.Fatalf("Normalize() = %q, %v; want v1.2.3-rc.1", got, err)
	}
	if _, err := semver.Normalize("1.2"); !errors.Is(err, semver.ErrInvalid) {
		t.Fatalf("Normalize(1.2) error = %v, want ErrInvalid", err)
	}
}

func TestPrecedenceOrder(t *testing.T) {
	t.Parallel()

	// Ordered from lowest to highest precedence, including the SemVer 2.0.0
	// specification example.
	ordered := []string{
		"0.9.9",
		"1.0.0-0",
		"1.0.0-1",
		"1.0.0-2",
		"1.0.0-10",
		"1.0.0-99999999999999999999",
		"1.0.0-alpha",
		"1.0.0-alpha.1",
		"1.0.0-alpha.beta",
		"1.0.0-beta",
		"1.0.0-beta.2",
		"1.0.0-beta.11",
		"1.0.0-rc.1",
		"1.0.0",
		"1.0.1-alpha.1",
		"1.0.1",
		"1.1.0",
		"1.10.0",
		"2.0.0",
		"10.0.0",
	}
	versions := make([]semver.Version, 0, len(ordered))
	for _, s := range ordered {
		v, err := semver.Parse(s)
		if err != nil {
			t.Fatalf("Parse(%q) error = %v", s, err)
		}
		versions = append(versions, v)
	}

	for i := range versions {
		for j := range versions {
			want := 0
			switch {
			case i < j:
				want = -1
			case i > j:
				want = 1
			}
			if got := versions[i].Compare(versions[j]); got != want {
				t.Errorf("Compare(%s, %s) = %d, want %d", versions[i], versions[j], got, want)
			}
		}
	}

	shuffled := slices.Clone(versions)
	rand.New(rand.NewPCG(1, 2)).Shuffle(len(shuffled), func(i, j int) {
		shuffled[i], shuffled[j] = shuffled[j], shuffled[i]
	})
	slices.SortFunc(shuffled, semver.Version.Compare)
	for i := range shuffled {
		if !shuffled[i].Equal(versions[i]) {
			t.Fatalf("sorted[%d] = %s, want %s", i, shuffled[i], versions[i])
		}
	}
}

func TestLessAndEqual(t *testing.T) {
	t.Parallel()

	a, b := parse(t, "v1.2.3-rc.1"), parse(t, "1.2.3")
	if !a.Less(b) || b.Less(a) {
		t.Fatalf("Less: prerelease must sort before stable")
	}
	if !a.Equal(parse(t, "1.2.3-rc.1")) {
		t.Fatalf("Equal: same version with and without v must be equal")
	}
}

func TestCompareStrings(t *testing.T) {
	t.Parallel()

	got, err := semver.Compare("v1.2.3", "1.2.4")
	if err != nil || got != -1 {
		t.Fatalf("Compare() = %d, %v; want -1", got, err)
	}
	if _, err := semver.Compare("bad", "1.2.3"); !errors.Is(err, semver.ErrInvalid) {
		t.Fatalf("Compare(bad) error = %v", err)
	}
	if _, err := semver.Compare("1.2.3", "bad"); !errors.Is(err, semver.ErrInvalid) {
		t.Fatalf("Compare(_, bad) error = %v", err)
	}
}

// FuzzParse checks that every accepted version survives a format and parse round trip.
func FuzzParse(f *testing.F) {
	for _, seed := range []string{"v1.2.3", "1.0.0-rc.1", "1.2.3+meta", "01.2.3", "v1.0.0-x.7.z.92"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, in string) {
		v, err := semver.Parse(in)
		if err != nil {
			return
		}
		again, err := semver.Parse(v.Tag())
		if err != nil {
			t.Fatalf("round trip of %q failed: %v", in, err)
		}
		if !again.Equal(v) || again.String() != v.String() {
			t.Fatalf("round trip of %q changed the version: %s != %s", in, again, v)
		}
	})
}
