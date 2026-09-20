package providers_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/onoja123/analyticsport/internal/analytics"
	"github.com/onoja123/analyticsport/internal/providers"
	"github.com/onoja123/analyticsport/internal/providers/brimble"
	"github.com/onoja123/analyticsport/internal/providers/cloudflare"
	"github.com/onoja123/analyticsport/internal/providers/netlify"
	"github.com/onoja123/analyticsport/internal/providers/pxxl"
	"github.com/onoja123/analyticsport/internal/providers/vercel"
)

func allProviders() []providers.Provider {
	return []providers.Provider{
		vercel.New(vercel.Options{BaseURL: "https://api.vercel.com"}),
		providers.NewManual(),
		netlify.New(netlify.Options{BaseURL: "https://api.netlify.com"}),
		pxxl.New(pxxl.Options{BaseURL: "https://gateway.pxxl.dev/api/v3"}),
		brimble.New(),
		cloudflare.New(),
	}
}

func TestProviderContract(t *testing.T) {
	for _, provider := range allProviders() {
		t.Run(string(provider.Name()), func(t *testing.T) {
			capabilities := provider.Capabilities()

			if capabilities.Name != provider.Name() {
				t.Fatalf("Capabilities().Name = %q, want %q", capabilities.Name, provider.Name())
			}
			if capabilities.Status != providers.StatusAvailable && capabilities.Status != providers.StatusPlanned {
				t.Fatalf("status = %q, want available or planned", capabilities.Status)
			}
			if len(capabilities.AuthMethods) == 0 {
				t.Fatal("no authentication method is declared")
			}

			for _, metric := range analytics.AllMetrics() {
				support, ok := capabilities.Metrics[metric]
				if !ok {
					t.Fatalf("metric %q has no declared support", metric)
				}
				if support.Supported && support.Quality == analytics.QualityUnsupported {
					t.Fatalf("metric %q is supported but its quality says otherwise", metric)
				}
				if !support.Supported && support.Note == "" {
					t.Fatalf("metric %q is unsupported but no reason is given", metric)
				}
			}

			for _, metric := range analytics.AllMetrics() {
				if provider.Supports(metric) != capabilities.Supports(metric) {
					t.Fatalf("Supports(%q) disagrees with the capability matrix", metric)
				}
			}

			if capabilities.HistoricalImport && !capabilities.Source {
				t.Fatal("historical import is offered but the provider is not declared a source")
			}
			if capabilities.HistoricalImport && len(capabilities.SupportedMetrics()) == 0 {
				t.Fatal("historical import is offered but no metric is supported")
			}
			if !capabilities.HistoricalImport && len(capabilities.Dimensions) > 0 {
				t.Fatal("dimensions are declared but no historical import is offered")
			}
			if capabilities.Status == providers.StatusPlanned && capabilities.HistoricalImport {
				t.Fatal("a planned provider must not offer historical import")
			}
			if len(capabilities.Limitations) == 0 {
				t.Fatal("no limitations are documented")
			}
			if capabilities.DocsURL == "" {
				t.Fatal("no documentation reference is given")
			}
		})
	}
}

func TestUnsupportedCapabilitiesFailLoudly(t *testing.T) {
	ctx := context.Background()
	conn := &providers.Connection{AccessToken: "token"}
	query := providers.AnalyticsQuery{Dimensions: []analytics.Dimension{analytics.DimensionTotal}}

	for _, provider := range allProviders() {
		capabilities := provider.Capabilities()
		if capabilities.HistoricalImport {
			continue
		}

		t.Run(string(provider.Name()), func(t *testing.T) {
			page, err := provider.GetAnalytics(ctx, conn, providers.RemoteProject{ID: "x"}, query)
			if err == nil {
				t.Fatalf("GetAnalytics returned %d rows instead of an unsupported error", len(page.Rows))
			}
			if !errors.Is(err, providers.ErrUnsupported) {
				t.Fatalf("error = %v, want it to wrap ErrUnsupported", err)
			}
			if providers.Kind(err) != providers.KindUnsupported {
				t.Fatalf("kind = %v, want unsupported_metric", providers.Kind(err))
			}
			if providers.Retryable(err) {
				t.Fatal("an unsupported capability was reported as retryable")
			}
		})
	}
}

func TestProvidersWithoutConnectionsRefuseToConnect(t *testing.T) {
	ctx := context.Background()

	for _, provider := range allProviders() {
		capabilities := provider.Capabilities()
		usesCredentials := false
		for _, method := range capabilities.AuthMethods {
			if method == providers.AuthToken || method == providers.AuthOAuth {
				usesCredentials = true
			}
		}
		if usesCredentials {
			continue
		}

		t.Run(string(provider.Name()), func(t *testing.T) {
			if _, err := provider.Connect(ctx, providers.ConnectConfig{Token: "anything"}); err == nil {
				t.Fatal("a provider that needs no credentials accepted a connection")
			}
		})
	}
}

func TestRegistry(t *testing.T) {
	registry := providers.NewRegistry(allProviders()...)

	if len(registry.All()) != len(allProviders()) {
		t.Fatalf("registry holds %d providers, want %d", len(registry.All()), len(allProviders()))
	}
	if len(registry.Capabilities()) != len(allProviders()) {
		t.Fatal("the capability matrix does not cover every provider")
	}

	if _, err := registry.Get(providers.NameVercel); err != nil {
		t.Fatalf("get vercel: %v", err)
	}
	if _, err := registry.Get(providers.Name("does-not-exist")); err == nil {
		t.Fatal("an unknown provider resolved")
	}
}

func TestEveryHostingProviderIsADestination(t *testing.T) {
	for _, provider := range allProviders() {
		if provider.Name() == providers.NameManual {
			continue
		}
		if !provider.Capabilities().Destination {
			t.Errorf("%s is not usable as a destination", provider.Name())
		}
	}
}

func TestCapabilityLimitationsAreInformative(t *testing.T) {
	for _, provider := range allProviders() {
		for _, limitation := range provider.Capabilities().Limitations {
			if len(strings.TrimSpace(limitation)) < 20 {
				t.Errorf("%s has an unhelpful limitation: %q", provider.Name(), limitation)
			}
		}
	}
}
