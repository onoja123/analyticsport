package tracking

import "strings"

var botTokens = []string{
	"bot", "crawler", "spider", "crawling",
	"googlebot", "bingbot", "yandexbot", "duckduckbot", "baiduspider",
	"slurp", "sogou", "exabot", "facebookexternalhit", "facebot",
	"ia_archiver", "applebot", "petalbot", "semrushbot", "ahrefsbot",
	"mj12bot", "dotbot", "seznambot", "gptbot", "ccbot", "claudebot",
	"curl/", "wget/", "python-requests", "python-urllib", "go-http-client",
	"java/", "okhttp", "axios/", "node-fetch", "libwww-perl", "httpclient",
	"headlesschrome", "phantomjs", "puppeteer", "playwright", "selenium",
	"lighthouse", "pingdom", "uptimerobot", "statuscake", "newrelicpinger",
	"postmanruntime", "insomnia", "apachebench", "vegeta", "k6/",
}

func IsBot(userAgent string) bool {
	if strings.TrimSpace(userAgent) == "" {
		return true
	}
	lowered := strings.ToLower(userAgent)
	for _, token := range botTokens {
		if strings.Contains(lowered, token) {
			return true
		}
	}
	return false
}
