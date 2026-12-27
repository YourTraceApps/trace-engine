//go:build !darwin

package models

func gpuCores() int { return 0 }
