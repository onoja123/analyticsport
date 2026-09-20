package app

import (
	"github.com/onoja123/analyticsport/internal/config"
	"github.com/onoja123/analyticsport/internal/providers"
	"github.com/onoja123/analyticsport/internal/providers/brimble"
	"github.com/onoja123/analyticsport/internal/providers/cloudflare"
	"github.com/onoja123/analyticsport/internal/providers/netlify"
	"github.com/onoja123/analyticsport/internal/providers/pxxl"
	"github.com/onoja123/analyticsport/internal/providers/vercel"
	"github.com/onoja123/analyticsport/pkg/httpclient"
)

func BuildProviderRegistry(cfg *config.Config, client *httpclient.Client) *providers.Registry {
	return providers.NewRegistry(
		vercel.New(vercel.Options{
			BaseURL:       cfg.Providers.Vercel.APIBaseURL,
			OAuthTokenURL: cfg.Providers.Vercel.TokenURL,
			ClientID:      cfg.Providers.Vercel.ClientID,
			ClientSecret:  cfg.Providers.Vercel.ClientSecret,
			HTTP:          client,
		}),
		providers.NewManual(),
		netlify.New(netlify.Options{
			BaseURL:       cfg.Providers.Netlify.APIBaseURL,
			OAuthTokenURL: cfg.Providers.Netlify.TokenURL,
			ClientID:      cfg.Providers.Netlify.ClientID,
			ClientSecret:  cfg.Providers.Netlify.ClientSecret,
			HTTP:          client,
		}),
		pxxl.New(pxxl.Options{BaseURL: cfg.Providers.Pxxl.APIBaseURL, HTTP: client}),
		brimble.New(),
		cloudflare.New(),
	)
}
