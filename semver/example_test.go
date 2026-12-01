package semver_test

import (
	"fmt"

	"github.com/cruffinoni/goreleasekit/semver"
)

// ExampleParse shows parsing a prerelease version given without the v.
func ExampleParse() {
	v, err := semver.Parse("1.4.0-rc.2")
	if err != nil {
		fmt.Println(err)
		return
	}
	fmt.Println(v.Tag(), v.String(), v.IsPrerelease())
	// Output: v1.4.0-rc.2 1.4.0-rc.2 true
}

// ExampleVersion_Compare shows that a prerelease sorts before its stable release.
func ExampleVersion_Compare() {
	stable, _ := semver.Parse("v1.4.0")
	candidate, _ := semver.Parse("v1.4.0-rc.2")
	fmt.Println(candidate.Compare(stable))
	// Output: -1
}

// ExampleNormalize shows normalisation to the tag form and rejection of build metadata.
func ExampleNormalize() {
	tag, err := semver.Normalize("2.0.0")
	fmt.Println(tag, err)

	_, err = semver.Normalize("2.0.0+build.1")
	fmt.Println(err)
	// Output:
	// v2.0.0 <nil>
	// invalid version "2.0.0+build.1": expected MAJOR.MINOR.PATCH[-PRERELEASE] without build metadata
}
