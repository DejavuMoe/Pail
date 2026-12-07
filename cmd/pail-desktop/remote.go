package main

import (
	"net/url"
	"strings"

	core "github.com/DejavuMoe/Pail/internal/app"
)

// Dialogs that delete data on the storage service open with remoteNoticeFor (bucket_dialogs.go), so
// that nobody takes them for a setting of Pail: it says that the change
// happens on the service and names the account and the service it goes to.
// Removing an account, by contrast, only touches this computer and says so.

// serviceLabel names the storage service of an account: the host of an
// S3-compatible endpoint, else AWS, followed by the region when there is one.
func serviceLabel(ac core.Account, region string) string {
	name := "AWS"
	if ac.Provider == core.ProviderS3 {
		name = ac.Endpoint
		if u, err := url.Parse(ac.Endpoint); err == nil && u.Host != "" {
			name = u.Host
		}
	}
	if region = strings.TrimSpace(region); region != "" {
		return name + " · " + region
	}
	return name
}

// bucketRegion is the region of one of the account's buckets as listed, else
// the account's own.
func (a *app) bucketRegion(bucket string) string {
	for _, b := range a.bucketsSig.Peek() {
		if b.Name == bucket && b.Region != "" {
			return b.Region
		}
	}
	return a.account().Region
}
