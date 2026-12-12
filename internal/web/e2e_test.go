//go:build e2e

package web_test

import (
	"strings"
	"testing"

	"github.com/mxschmitt/playwright-go"
)

// TestDashboardBrowser drives the real dashboard in Chromium: token URL,
// timeline render, and event detail navigation. Run with `task e2e`
// (nightly CI installs the browser).
func TestDashboardBrowser(t *testing.T) {
	ts, _ := setup(t)
	pw, err := playwright.Run()
	if err != nil {
		t.Fatalf("playwright run: %v", err)
	}
	defer func() { _ = pw.Stop() }()
	browser, err := pw.Chromium.Launch()
	if err != nil {
		t.Fatalf("launch chromium: %v", err)
	}
	defer func() { _ = browser.Close() }()
	page, err := browser.NewPage()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := page.Goto(ts.URL + "/?token=" + testToken); err != nil {
		t.Fatal(err)
	}
	content, err := page.Content()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "Live timeline") || !strings.Contains(content, "tools/call") {
		t.Fatalf("timeline did not render traffic: %.300s", content)
	}
	if err := page.Locator("a[href='/events/1']").First().Click(); err != nil {
		t.Fatal(err)
	}
	content, err = page.Content()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(content, "Payload") {
		t.Fatalf("event detail did not render: %.300s", content)
	}
}
