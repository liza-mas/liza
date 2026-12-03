// Package artifact freezes A2's artifact surfaces on Linux only: every other
// file is //go:build linux. This untagged file keeps the package buildable
// elsewhere, so go test (and make oracle-check on macOS) reports no tests
// instead of failing setup on "build constraints exclude all Go files".
package artifact
