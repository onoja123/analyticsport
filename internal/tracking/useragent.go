package tracking

import "strings"

type Client struct {
	DeviceType     string
	Browser        string
	BrowserVersion string
	OS             string
}

const (
	DeviceDesktop = "desktop"
	DeviceMobile  = "mobile"
	DeviceTablet  = "tablet"
	DeviceTV      = "tv"
	DeviceUnknown = ""
)

var browserRules = []struct {
	token string
	name  string
}{
	{"edg/", "Edge"},
	{"edga/", "Edge"},
	{"edgios/", "Edge"},
	{"opr/", "Opera"},
	{"opera", "Opera"},
	{"samsungbrowser/", "Samsung Internet"},
	{"yabrowser/", "Yandex"},
	{"vivaldi/", "Vivaldi"},
	{"brave/", "Brave"},
	{"firefox/", "Firefox"},
	{"fxios/", "Firefox"},
	{"chrome/", "Chrome"},
	{"crios/", "Chrome"},
	{"safari/", "Safari"},
}

var osRules = []struct {
	token string
	name  string
}{
	{"windows nt", "Windows"},
	{"android", "Android"},
	{"iphone os", "iOS"},
	{"cpu os", "iOS"},
	{"ipad", "iOS"},
	{"mac os x", "macOS"},
	{"cros", "ChromeOS"},
	{"linux", "Linux"},
}

func ParseUserAgent(ua string) Client {
	lowered := strings.ToLower(ua)
	if lowered == "" {
		return Client{}
	}

	client := Client{OS: matchOS(lowered), DeviceType: matchDevice(lowered)}
	for _, rule := range browserRules {
		if idx := strings.Index(lowered, rule.token); idx >= 0 {
			client.Browser = rule.name
			client.BrowserVersion = versionAfter(lowered, idx+len(rule.token))
			break
		}
	}
	return client
}

func matchOS(lowered string) string {
	for _, rule := range osRules {
		if strings.Contains(lowered, rule.token) {
			return rule.name
		}
	}
	return ""
}

func matchDevice(lowered string) string {
	switch {
	case strings.Contains(lowered, "smart-tv"), strings.Contains(lowered, "smarttv"),
		strings.Contains(lowered, "appletv"), strings.Contains(lowered, "googletv"):
		return DeviceTV
	case strings.Contains(lowered, "ipad"), strings.Contains(lowered, "tablet"),
		strings.Contains(lowered, "kindle"), strings.Contains(lowered, "playbook"):
		return DeviceTablet
	case strings.Contains(lowered, "android") && !strings.Contains(lowered, "mobile"):
		return DeviceTablet
	case strings.Contains(lowered, "mobi"), strings.Contains(lowered, "iphone"),
		strings.Contains(lowered, "ipod"), strings.Contains(lowered, "windows phone"):
		return DeviceMobile
	case lowered == "":
		return DeviceUnknown
	default:
		return DeviceDesktop
	}
}

func versionAfter(s string, start int) string {
	const maxVersionLength = 12
	end := start
	dots := 0
	for end < len(s) && end-start < maxVersionLength {
		c := s[end]
		switch {
		case c >= '0' && c <= '9':
		case c == '.':
			dots++
			if dots > 1 {
				return s[start:end]
			}
		default:
			return s[start:end]
		}
		end++
	}
	return s[start:end]
}
