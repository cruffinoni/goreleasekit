package updater

import "github.com/cruffinoni/goreleasekit/release"

// Stage identifies a step of an update.
type Stage int

// Update stages, reported in this order.
const (
	StageResolve Stage = iota + 1
	StageChecksums
	StageDownload
	StageVerify
	StageExtract
	StageReplace
	StageDone
)

// String returns a lowercase name such as "download".
func (s Stage) String() string {
	switch s {
	case StageResolve:
		return "resolve"
	case StageChecksums:
		return "checksums"
	case StageDownload:
		return "download"
	case StageVerify:
		return "verify"
	case StageExtract:
		return "extract"
	case StageReplace:
		return "replace"
	case StageDone:
		return "done"
	default:
		return "unknown"
	}
}

// Progress describes the state of an update. Callers render it however they
// like; the updater never writes to the terminal.
type Progress struct {
	Stage Stage
	// Release is the release being installed; it is empty during
	// StageResolve when the latest release is being looked up.
	Release release.Release
	// Done and Total count archive bytes during StageDownload. Total is -1
	// when the server does not announce a size. Both are zero otherwise.
	Done  int64
	Total int64
}

// ProgressFunc receives progress updates. It is called synchronously from
// the goroutine running the update, so it must return quickly.
type ProgressFunc func(Progress)
