//go:build !windows

package main

import "time"

type processUsage struct{}

func trackProcess(_ int, _ time.Time) processUsage { return processUsage{} }
func (*processUsage) close()                       {}
func (*processUsage) sample() *usageView           { return nil }
