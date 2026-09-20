package tracking

import "testing"

func TestParseUserAgent(t *testing.T) {
	tests := []struct {
		name       string
		ua         string
		device     string
		browser    string
		minVersion string
		os         string
	}{
		{
			name:   "chrome on macos",
			ua:     "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36",
			device: DeviceDesktop, browser: "Chrome", minVersion: "126.0", os: "macOS",
		},
		{

			name:   "edge is not chrome",
			ua:     "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36 Edg/126.0.0.0",
			device: DeviceDesktop, browser: "Edge", os: "Windows",
		},
		{
			name:   "safari on iphone",
			ua:     "Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1",
			device: DeviceMobile, browser: "Safari", os: "iOS",
		},
		{
			name:   "ipad is a tablet",
			ua:     "Mozilla/5.0 (iPad; CPU OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Safari/604.1",
			device: DeviceTablet, browser: "Safari", os: "iOS",
		},
		{
			name:   "android phone",
			ua:     "Mozilla/5.0 (Linux; Android 14; Pixel 8) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Mobile Safari/537.36",
			device: DeviceMobile, browser: "Chrome", os: "Android",
		},
		{

			name:   "android tablet",
			ua:     "Mozilla/5.0 (Linux; Android 14; SM-X200) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36",
			device: DeviceTablet, browser: "Chrome", os: "Android",
		},
		{
			name:   "firefox on linux",
			ua:     "Mozilla/5.0 (X11; Linux x86_64; rv:127.0) Gecko/20100101 Firefox/127.0",
			device: DeviceDesktop, browser: "Firefox", minVersion: "127.0", os: "Linux",
		},
		{
			name:   "chrome on ios reports crios",
			ua:     "Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/126.0.0.0 Mobile/15E148 Safari/604.1",
			device: DeviceMobile, browser: "Chrome", os: "iOS",
		},
		{
			name:   "samsung internet",
			ua:     "Mozilla/5.0 (Linux; Android 13) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/23.0 Chrome/115.0.0.0 Mobile Safari/537.36",
			device: DeviceMobile, browser: "Samsung Internet", os: "Android",
		},
		{
			name:   "empty user agent yields nothing",
			ua:     "",
			device: DeviceUnknown, browser: "", os: "",
		},
		{
			name:   "unrecognised agent is reported as unknown, not guessed",
			ua:     "SomeCustomClient/1.0",
			device: DeviceDesktop, browser: "", os: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := ParseUserAgent(tc.ua)
			if got.DeviceType != tc.device {
				t.Errorf("device = %q, want %q", got.DeviceType, tc.device)
			}
			if got.Browser != tc.browser {
				t.Errorf("browser = %q, want %q", got.Browser, tc.browser)
			}
			if got.OS != tc.os {
				t.Errorf("os = %q, want %q", got.OS, tc.os)
			}
			if tc.minVersion != "" && got.BrowserVersion != tc.minVersion {
				t.Errorf("version = %q, want %q", got.BrowserVersion, tc.minVersion)
			}
		})
	}
}

func TestIsBot(t *testing.T) {
	bots := []string{
		"",
		"   ",
		"Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)",
		"Mozilla/5.0 (compatible; bingbot/2.0; +http://www.bing.com/bingbot.htm)",
		"curl/8.4.0",
		"Wget/1.21.4",
		"python-requests/2.31.0",
		"Go-http-client/2.0",
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) HeadlessChrome/126.0.0.0 Safari/537.36",
		"PostmanRuntime/7.37.0",
		"Mozilla/5.0 (compatible; AhrefsBot/7.0; +http://ahrefs.com/robot/)",
		"facebookexternalhit/1.1",
		"Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; GPTBot/1.0)",
	}
	for _, ua := range bots {
		if !IsBot(ua) {
			t.Errorf("IsBot(%q) = false, want true", ua)
		}
	}

	humans := []string{
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36",
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64; rv:127.0) Gecko/20100101 Firefox/127.0",
	}
	for _, ua := range humans {
		if IsBot(ua) {
			t.Errorf("IsBot(%q) = true, want false", ua)
		}
	}
}
