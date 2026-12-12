package chromium

import (
	"context"
	"os"
	"strings"

	foundation "github.com/4evy/tweezle/addons/foundation/chrome"
	"github.com/4evy/tweezle/addons/foundation/chrome/extensions"
)

type browserIdentity = foundation.BrowserIdentity

func (browser Browser) extensionHTTPClient(
	ctx context.Context,
	launcher string,
	excludedIDs map[string]bool,
) (extensions.HTTPClient, error) {
	client := browser.Extensions.Network.HTTPClient(os.Getenv(envGitHubToken))
	needsChromeVersion := client.ChromeVersion == "" && browser.Extensions.RequiresChromeVersion(excludedIDs)
	needsUserAgent := client.UserAgent == "" && browser.Extensions.RequiresDownload(excludedIDs)
	if !needsChromeVersion && !needsUserAgent {
		return client, nil
	}
	identity, err := browser.readIdentity(ctx, launcher)
	if err != nil {
		// When provisioning has no display or executable, use the latest Chrome
		// fallback while honoring caller cancellation
		return client, ctx.Err()
	}
	if client.UserAgent == "" {
		client.UserAgent = identity.UserAgent
	}
	if client.ChromeVersion == "" {
		product, version, _ := strings.Cut(identity.Product, "/")
		if (product == "Chrome" || product == "Chromium") &&
			extensions.ValidExternalVersion(version) {
			client.ChromeVersion = version
		}
	}
	return client, nil
}
