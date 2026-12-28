//go:build !unix

package engine

func diskSpace(string) (free, total int64) { return -1, -1 }
