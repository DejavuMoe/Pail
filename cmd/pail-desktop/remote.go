package main

import (
	"net/url"
	"strings"

	"github.com/DejavuMoe/Pail/cmd/pail-desktop/icons"
	"github.com/DejavuMoe/Pail/cmd/pail-desktop/locales"
	core "github.com/DejavuMoe/Pail/internal/app"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// Dialogs that delete data on the storage service open with remoteNotice, so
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
	for _, b := range a.buckets {
		if b.Name == bucket && b.Region != "" {
			return b.Region
		}
	}
	return a.account().Region
}

// remoteNotice is a Danger-tinted box: a cloud icon, the heading "On the
// storage service", msg, and the account and service the change goes to.
// Three cues (icon, wash and heading) tell it from a warning about Pail itself.
func (a *app) remoteNotice(msg, bucket string) {
	ac := a.account()
	ui.Column().Style(
		s.Gap(8), s.Padding(10, 12), s.Radius(RadiusControl),
		s.Background(s.Palette.Danger.Alpha(0.10)),
		s.BorderWidth(1), s.BorderColor(s.Palette.Danger.Alpha(0.35)),
	).Children(func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Start)).Children(func() {
			// 2 down puts the cloud's middle on the middle of the heading's
			// capitals (13px, 600), as the icons of the sidebar sit on theirs.
			ui.Icon(icons.Get("cloud")).Style(s.FontSize(14), s.TextColor(s.Palette.Danger), s.NoShrink(true), s.Margin(2, 0, 0, 0))
			ui.Column().Style(s.Gap(2), s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text(locales.RemoteHeading()).Style(s.FontSize(sizeBody), s.FontWeight(600), s.TextColor(s.Palette.Text))
				ui.Text(msg).Style(s.FontSize(sizeSecondary), s.TextColor(s.Palette.Text))
			})
		})
		ui.Column().Style(s.Gap(6), s.Padding(0, 0, 0, 22)).Children(func() {
			fieldRow(locales.CommonAccount(), ac.Name, false)
			fieldRow(locales.RemoteService(), serviceLabel(ac, a.bucketRegion(bucket)), false)
		})
	})
}
