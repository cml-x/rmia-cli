//go:build !windows

package main

import "os"

func showsColors(*os.File) bool { return os.Getenv("TERM") != "dumb" }
