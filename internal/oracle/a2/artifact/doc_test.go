// Package artifact freezes A2's artifact surfaces on Linux only: every other
// file is //go:build linux. This untagged file keeps the package buildable
// elsewhere, so go test reports no tests instead of failing setup on "build
// constraints exclude all Go files". Off Linux, make oracle-check runs this
// package in a Linux container (ADR-0219, 2026-12-07 amendment).
package artifact
