//go:build !unix

package engine

import "os"

func fileID(os.FileInfo) string { return "" }

func diskSpace(string) (free, total int64) { return -1, -1 }

func allocated(string) int64 { return 0 }
