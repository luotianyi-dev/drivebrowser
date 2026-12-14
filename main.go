package main

import (
	"context"
	"errors"
	"flag"
	"html/template"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"drivebrowser/internal/browser"
	"drivebrowser/internal/buildinfo"
	"drivebrowser/internal/cache"
	"drivebrowser/internal/config"
	"drivebrowser/internal/gdrive"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:]); err != nil && !errors.Is(err, flag.ErrHelp) {
		slog.Error("drivebrowser stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	cfg, err := config.Load(args, os.Stdout)
	if err != nil {
		return err
	}
	credentials, err := cfg.Credentials()
	if err != nil {
		return err
	}
	customFooterHTML, err := cfg.FooterCustomHTML()
	if err != nil {
		clear(credentials)
		return err
	}
	startup, cancel := context.WithTimeout(ctx, 30*time.Second)
	drive, err := gdrive.New(startup, credentials, cfg.Google.ImpersonateUser, cfg.Google.RootFolderID)
	cancel()
	clear(credentials)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", cfg.Server.Listen)
	if err != nil {
		return err
	}
	officeExport := cfg.Google.NativeExport == config.ExportOffice
	var driveSource browser.Drive = drive
	if cfg.Cache.Backend == config.CacheBackendMemory {
		ttl, err := cfg.Cache.TTLDuration()
		if err != nil {
			_ = listener.Close()
			return err
		}
		scanInterval, err := cfg.Cache.ScanIntervalDuration()
		if err != nil {
			_ = listener.Close()
			return err
		}
		tree := cache.NewTree(ctx, drive, cache.NewMemoryStore(), cache.Options{
			TTL:             ttl,
			ScanInterval:    scanInterval,
			ScanConcurrency: cfg.Cache.ScanConcurrency,
			Mask:            cfg.Rules.Mask,
			Disallow:        cfg.Rules.Disallow,
			OfficeExport:    officeExport,
		})
		defer tree.Close()
		driveSource = tree
	}
	info := buildinfo.Current()
	footer := browser.Footer{
		Version:    info.Version,
		Commit:     info.Commit,
		ShowCommit: info.IsTag,
		BuildTime:  info.BuildTime,
		GoVersion:  info.GoVersion,
		ShowDebug:  cfg.UI.FooterShowDebugInfo,
		ABVersion:  cfg.UI.FooterABTestHintText,
		CustomHTML: template.HTML(customFooterHTML),
	}
	sizeUnit := "iec"
	if cfg.UI.FilelistSizeUnitSI {
		sizeUnit = "si"
	}
	server := &http.Server{
		Handler: browser.New(driveSource, cfg.UI.SiteName, cfg.Rules.Mask, cfg.Rules.Disallow, officeExport, footer).
			WithUI(browser.UI{
				SizeUnit:           sizeUnit,
				SizeMaxUnit:        cfg.UI.FilelistSizeMaxUnit,
				SizePrecision:      cfg.UI.FilelistSizePrecision,
				HomeTitleMode:      cfg.UI.TitleHomeMode,
				TitleSeparator:     cfg.UI.TitleSeparator,
				BreadcrumbRootMode: cfg.UI.BreadcrumbHomeMode,
				BreadcrumbRootText: cfg.UI.BreadcrumbHomeText,
				FixedRowHeight:     cfg.UI.FilelistHeightFixed,
			}).
			WithPublicDir(cfg.Server.PublicDirectory).
			WithStrictCSP(cfg.Server.StrictCSP).
			WithDownloadDomains(cfg.Server.DownloadDomains).
			WithI18n(browser.I18nOverrides{
				EN: browser.LocaleOverrides{
					SiteName:           cfg.I18n.EN.SiteName,
					BreadcrumbHomeText: cfg.I18n.EN.BreadcrumbHomeText,
				},
				ZhHans: browser.LocaleOverrides{
					SiteName:           cfg.I18n.ZhHans.SiteName,
					BreadcrumbHomeText: cfg.I18n.ZhHans.BreadcrumbHomeText,
				},
				ZhHant: browser.LocaleOverrides{
					SiteName:           cfg.I18n.ZhHant.SiteName,
					BreadcrumbHomeText: cfg.I18n.ZhHant.BreadcrumbHomeText,
				},
			}),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	shutdown := make(chan error, 1)
	go func() {
		<-ctx.Done()
		deadline, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(deadline); err != nil {
			shutdown <- server.Close()
			return
		}
		shutdown <- nil
	}()
	slog.Info("drivebrowser listening", "address", listener.Addr())
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return <-shutdown
}
