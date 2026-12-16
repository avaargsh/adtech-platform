package main

import "github.com/avaargsh/adtech-platform/internal/campaignstatus"

func validHistoricalVersion(version string) bool {
	return campaignstatus.ValidHistoricalVersion(version)
}
