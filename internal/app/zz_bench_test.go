package app

import "testing"

func BenchmarkReadDirUsrBin(b *testing.B) {
	for b.Loop() {
		readDir("/usr/bin", 0)
	}
}
