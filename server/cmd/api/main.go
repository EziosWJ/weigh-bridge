// Command api starts the Go REST API.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	_ "github.com/EziosWJ/weighbridge/server/docs"
	"github.com/EziosWJ/weighbridge/server/internal/agentbridge"
	"github.com/EziosWJ/weighbridge/server/internal/agentmaintenance"
	"github.com/EziosWJ/weighbridge/server/internal/agentprinter"
	p "github.com/EziosWJ/weighbridge/server/internal/agentproto"
	"github.com/EziosWJ/weighbridge/server/internal/app"
	"github.com/EziosWJ/weighbridge/server/internal/audit"
	"github.com/EziosWJ/weighbridge/server/internal/auth"
	"github.com/EziosWJ/weighbridge/server/internal/camera"
	"github.com/EziosWJ/weighbridge/server/internal/config"
	"github.com/EziosWJ/weighbridge/server/internal/dept"
	"github.com/EziosWJ/weighbridge/server/internal/dictionary"
	"github.com/EziosWJ/weighbridge/server/internal/filemgmt"
	"github.com/EziosWJ/weighbridge/server/internal/localsite"
	"github.com/EziosWJ/weighbridge/server/internal/logmgmt"
	"github.com/EziosWJ/weighbridge/server/internal/monitoring"
	"github.com/EziosWJ/weighbridge/server/internal/notification"
	platformdatabase "github.com/EziosWJ/weighbridge/server/internal/platform/database"
	"github.com/EziosWJ/weighbridge/server/internal/rbac"
	"github.com/EziosWJ/weighbridge/server/internal/serialscanner"
	"github.com/EziosWJ/weighbridge/server/internal/sysconfig"
	"github.com/EziosWJ/weighbridge/server/internal/usermgmt"
	"github.com/EziosWJ/weighbridge/server/internal/wecomnotify"
	"github.com/EziosWJ/weighbridge/server/internal/weighing"
	"github.com/gin-gonic/gin"
)

const defaultUserPassword = "admin123"

// @title Weighbridge Server API
// @version 0.1.0
// @description System APIs and server-backed testing weighbridge workflows; formal device integration is not implemented.
// @BasePath /
// @securityDefinitions.apikey BearerAuth
// @in header
// @name Authorization
func main() {
	cfg, err := config.Load()
	if err != nil {
		slog.Error("load configuration", "error", err)
		os.Exit(1)
	}

	database, err := platformdatabase.Open(context.Background(), cfg.Database)
	if err != nil {
		slog.Error("open database", "error", err)
		os.Exit(1)
	}
	defer func() {
		if err := database.Close(); err != nil {
			applicationLogger := slog.Default()
			applicationLogger.Error("close database", "error", err)
		}
	}()

	if cfg.Environment == config.EnvironmentProd {
		if err := localsite.CheckAdminBootstrap(context.Background(), database.GORM); err != nil {
			slog.Error("prepare local administrator", "error", err)
			os.Exit(1)
		}
	}
	// Freeze the database-backed title onto any legacy tickets without a snapshot.
	ticketTitle, err := sysconfig.ReadTicketTitle(context.Background(), database.GORM, false)
	if err != nil {
		slog.Error("read ticket title configuration", "error", err)
		os.Exit(1)
	}
	if err := weighing.FreezeLegacyTicketTitles(context.Background(), database.GORM, ticketTitle); err != nil {
		slog.Error("freeze legacy ticket titles", "error", err)
		os.Exit(1)
	}
	authService, err := newAuthService(database, cfg.JWT, cfg.Auth.LoginGuard)
	if err != nil {
		slog.Error("build authentication service", "error", err)
		os.Exit(1)
	}

	rbacService, err := rbac.NewService(rbac.NewRepository(database.GORM))
	if err != nil {
		slog.Error("build RBAC service", "error", err)
		os.Exit(1)
	}
	deptService, err := dept.NewService(dept.NewRepository(database.GORM))
	if err != nil {
		slog.Error("build department service", "error", err)
		os.Exit(1)
	}
	notificationRepository := notification.NewRepository(database.GORM)
	userService, err := usermgmt.NewService(usermgmt.NewRepository(database.GORM, notificationRepository), defaultUserPassword)
	if err != nil {
		slog.Error("build user service", "error", err)
		os.Exit(1)
	}
	dictionaryService, err := dictionary.NewService(dictionary.NewRepository(database.GORM))
	if err != nil {
		slog.Error("build dictionary service", "error", err)
		os.Exit(1)
	}
	configService := sysconfig.NewService(sysconfig.NewRepository(database.GORM))
	intervalChanged := make(chan time.Time, 1)
	configService.SetMasterSyncIntervalChanged(func() {
		select {
		case intervalChanged <- time.Now():
		default:
			select {
			case <-intervalChanged:
			default:
			}
			select {
			case intervalChanged <- time.Now():
			default:
			}
		}
	})
	fileStorage, err := filemgmt.NewLocalStorage(cfg.File.StorageRoot)
	if err != nil {
		slog.Error("build file storage", "error", err)
		os.Exit(1)
	}
	fileService, err := filemgmt.NewService(filemgmt.NewRepository(database.GORM), fileStorage)
	if err != nil {
		slog.Error("build file service", "error", err)
		os.Exit(1)
	}
	logService, err := logmgmt.NewService(logmgmt.NewRepository(database.GORM), configService)
	if err != nil {
		slog.Error("build log service", "error", err)
		os.Exit(1)
	}
	notificationService, err := notification.NewService(notificationRepository)
	if err != nil {
		slog.Error("build notification service", "error", err)
		os.Exit(1)
	}

	var collector monitoring.Collector
	if cfg.Monitoring.Enabled && cfg.Monitoring.Source == "unix" {
		collector = monitoring.NewUnixCollector(cfg.Monitoring.SocketPath)
	} else if cfg.Monitoring.Enabled {
		collector, err = monitoring.NewNativeCollector()
		if err != nil {
			slog.Error("build host resource collector", "error", err)
			os.Exit(1)
		}
	}
	monitoringService := monitoring.NewService(monitoring.NewRepository(database.GORM), collector, nil, monitoring.WithTimeout(cfg.Monitoring.Timeout), monitoring.WithEnabled(cfg.Monitoring.Enabled))

	weighRepo := weighing.NewRepository(database.GORM, weighing.RuntimeOptions{SessionTTL: cfg.Weighing.SessionTTL})
	managed, err := weighRepo.AgentConfigs(context.Background(), cfg.Weighing.ImageDir)
	if err != nil {
		slog.Error("load local Agent binding", "error", err)
		os.Exit(1)
	}
	agents := agentbridge.NewMultiple(managed)
	agents.SetLocalImageDir(cfg.Weighing.ImageDir)
	agents.SetResolver(func(ctx context.Context, scaleCode string) (agentbridge.Config, error) {
		status, err := localsite.ReadStatus(ctx, database.GORM)
		if err != nil || !status.Configured {
			return agentbridge.Config{}, fmt.Errorf("local factory is not configured")
		}
		site, e := weighRepo.ResourceScaleSite(ctx, scaleCode)
		if e != nil || site != status.SiteCode {
			return agentbridge.Config{}, fmt.Errorf("Agent outside local factory")
		}
		return weighRepo.AgentConfig(ctx, scaleCode, cfg.Weighing.ImageDir)
	})
	// ADR 0030: a keyless Agent only knows the Server address. The local
	// factory and its sole scale are resolved here, never created by a device.
	agents.SetLocalResolver(func(ctx context.Context) (agentbridge.Config, error) {
		status, err := localsite.ReadStatus(ctx, database.GORM)
		if err != nil {
			return agentbridge.Config{}, err
		}
		if !status.Configured {
			return agentbridge.Config{}, agentbridge.ErrSiteNotInitialized
		}
		return weighRepo.LocalAgentConfig(ctx, cfg.Weighing.ImageDir)
	})
	// Runtime reports update only the last-known effective state. Restore points
	// are created explicitly through the configuration-backup API.
	maintenanceStore := agentmaintenance.NewRepository(database.GORM)
	agents.SetConfigStateHandler(func(ctx context.Context, scaleCode string, effective *p.EffectiveConfig, _ *p.ConfigBackup) {
		if effective != nil {
			if err := maintenanceStore.SaveEffectiveConfig(ctx, scaleCode, *effective); err != nil {
				slog.Warn("persist effective Agent configuration", "scale", scaleCode, "error", err)
			}
		}
	})
	weighService := weighing.NewService(weighRepo, agents)
	if err := weighService.ConfigureMasterSync(context.Background(), cfg.MasterSync.Enabled, cfg.MasterSync.Address); err != nil {
		slog.Error("configure master sync", "error", err)
		os.Exit(1)
	}

	cameraService := camera.NewServiceWithDefaults(camera.NewRepository(database.GORM), cfg.Weighing.ImageDir)
	weighService.SetCamera(cameraService)
	var wecomKey []byte
	if cfg.WeCom.SecretKey != "" {
		key, keyErr := cfg.WeCom.SecretKeyBytes()
		if keyErr != nil {
			slog.Error("load wecom.secret_key", "error", keyErr)
			os.Exit(1)
		}
		wecomKey = key
	} else {
		slog.Warn("wecom.secret_key is not configured; WeCom bot Secret cannot be saved or decrypted")
	}
	wecomRepo := wecomnotify.NewRepository(database.GORM)
	wecomService := wecomnotify.NewService(wecomRepo, wecomKey, cameraService, agents)
	var remoteMaintenance *agentmaintenance.Remote
	if cfg.Maintenance.IsEnabled() {
		remoteMaintenance = agentmaintenance.NewRemote(agents, func(ctx context.Context) (agentprinter.Config, error) {
			status, err := weighService.LocalStatus(ctx)
			if err != nil {
				return agentprinter.Config{}, err
			}
			if !status.Configured {
				return agentprinter.Config{}, fmt.Errorf("请先完成本厂配置")
			}
			return weighRepo.BoundMaintenanceConfig(ctx, status.SiteCode, "", "http://127.0.0.1"+apiPort(cfg.HTTP.Address))
		}, weighService.BeginMaintenance)
		remoteMaintenance.SetStore(maintenanceStore)
	}
	serialScanner := serialscanner.NewService(
		serialscanner.NewRepository(database.GORM),
		func(ctx context.Context, code, source, device string) (any, error) {
			event := audit.Event{Metadata: audit.Metadata{
				ActorID: 0, RequestID: fmt.Sprintf("serial-%d", time.Now().UnixNano()),
				ClientIP: "unix", UserAgent: "serial-agent", RequestMethod: http.MethodPost,
				RequestURL: "/api/internal/weighing/mobile-handoffs/scan",
			}}
			return weighService.ScanMobileCode(ctx, code, source, device, event)
		},
	)
	application, err := app.New(*cfg, database, app.Dependencies{
		Auth:              authService,
		RBAC:              rbacService,
		Department:        deptService,
		User:              userService,
		Dictionary:        dictionaryService,
		SysConfig:         configService,
		File:              fileService,
		Log:               logService,
		Notification:      notificationService,
		Monitoring:        monitoringService,
		RemoteMaintenance: remoteMaintenance,
		AuditRecorder:     audit.NewRecorder(database.GORM),
		Weighing:          weighService,
		Camera:            cameraService,
		SerialScanner:     serialScanner,
		WeComNotify:       wecomService,
	})
	if err != nil {
		slog.Error("build application", "error", err)
		os.Exit(1)
	}
	wecomWorker, err := wecomnotify.NewWorker(wecomRepo, wecomService, wecomnotify.NewLocalImages(cameraService, agents), wecomnotify.WorkerConfig{Logger: application.Logger})
	if err != nil {
		slog.Error("build wecom notification worker", "error", err)
		os.Exit(1)
	}
	var serialSocket *serialscanner.UnixServer
	if socketPath := cfg.SerialAgent.SocketPath; socketPath != "" {
		internalRouter := gin.New()
		internalRouter.Use(gin.Recovery())
		serialScanner.RegisterInternal(internalRouter)
		serialSocket, err = serialscanner.ListenUnix(socketPath, internalRouter)
		if err != nil {
			slog.Error("start serial scanner socket", "path", socketPath, "error", err)
			os.Exit(1)
		}
		defer func() {
			if err := serialSocket.Close(); err != nil {
				slog.Warn("close serial scanner socket", "error", err)
			}
		}()
		application.Logger.Info("serial scanner socket started", "path", socketPath)
	}
	monitoringContext, stopMonitoring := context.WithCancel(context.Background())
	cameraService.Start(monitoringContext)
	wecomService.Start(monitoringContext)
	go wecomWorker.Run(monitoringContext)
	wecomSummaryScheduler := &wecomnotify.SummaryScheduler{Store: wecomRepo, Logger: application.Logger}
	go wecomSummaryScheduler.Run(monitoringContext)
	if cfg.MasterSync.Enabled {
		go weighService.RunTemporaryPartySyncWorker(monitoringContext)
		go weighService.RunTaskSyncWorker(monitoringContext)
		go func() {
			ticker := time.NewTicker(3 * time.Second)
			defer ticker.Stop()
			for {
				weighService.RunMobilePrintCommands(monitoringContext)
				select {
				case <-monitoringContext.Done():
					return
				case <-ticker.C:
				}
			}
		}()
		go func() {
			ticker := time.NewTicker(10 * time.Second)
			defer ticker.Stop()
			for {
				_ = weighService.RunTicketSync(monitoringContext)
				_ = weighService.RunSyncV4(monitoringContext)
				_ = weighService.RunSyncV5(monitoringContext)
				select {
				case <-monitoringContext.Done():
					return
				case <-ticker.C:
				}
			}
		}()
		go func() {
			_ = weighService.RunScheduledSyncReconcile(monitoringContext, configService)
			for {
				timer := time.NewTimer(weighService.NextSyncReconcileDelay(monitoringContext, configService))
				select {
				case <-monitoringContext.Done():
					timer.Stop()
					return
				case <-timer.C:
					_ = weighService.RunScheduledSyncReconcile(monitoringContext, configService)
				}
			}
		}()
		go func() {
			interval := func() time.Duration {
				value, err := configService.GetByKey(monitoringContext, sysconfig.MasterSyncIntervalKey)
				if err != nil || value == nil {
					return time.Hour
				}
				minutes, err := strconv.Atoi(value.ConfigValue)
				if err != nil || minutes < 1 || minutes > 10080 {
					return time.Hour
				}
				return time.Duration(minutes) * time.Minute
			}
			timer := time.NewTimer(interval())
			defer timer.Stop()
			for {
				select {
				case <-monitoringContext.Done():
					return
				case savedAt := <-intervalChanged:
					if !timer.Stop() {
						select {
						case <-timer.C:
						default:
						}
					}
					delay := time.Until(savedAt.Add(interval()))
					if delay < 0 {
						delay = 0
					}
					timer.Reset(delay)
				case <-timer.C:
					_ = weighService.RunMasterSync(monitoringContext, "automatic")
					timer.Reset(interval())
				}
			}
		}()
	}

	monitoringDone := make(chan struct{})
	if cfg.Monitoring.Enabled {
		go func() {
			defer close(monitoringDone)
			monitoringService.Run(monitoringContext)
		}()
	} else {
		close(monitoringDone)
	}
	defer stopMonitoring()

	server := &http.Server{
		Addr:              cfg.HTTP.Address,
		Handler:           application.Router,
		ReadHeaderTimeout: cfg.HTTP.ReadHeaderTimeout,
		ReadTimeout:       cfg.HTTP.ReadTimeout,
		WriteTimeout:      cfg.HTTP.WriteTimeout,
		IdleTimeout:       cfg.HTTP.IdleTimeout,
	}

	go func() {
		application.Logger.Info("HTTP server started", "address", cfg.HTTP.Address)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			application.Logger.Error("HTTP server failed", "error", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	notificationService.Close()
	stopMonitoring()
	<-monitoringDone

	shutdownContext, cancel := context.WithTimeout(context.Background(), cfg.HTTP.ShutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownContext); err != nil {
		application.Logger.Error("HTTP server shutdown failed", "error", err)
		os.Exit(1)
	}
	application.Logger.Info("HTTP server stopped")
}

func newAuthService(database *platformdatabase.Database, jwtConfig config.JWTConfig, guardConfig config.LoginGuardConfig) (*auth.Service, error) {
	tokens, err := auth.NewTokenManager(auth.TokenConfig{
		SigningKey: jwtConfig.Secret,
		Issuer:     jwtConfig.Issuer,
		Audience:   jwtConfig.Audience,
		TTL:        jwtConfig.TTL,
	})
	if err != nil {
		return nil, err
	}
	loginGuard, err := auth.NewLoginGuard(auth.LoginGuardConfig{
		IPWindow:            guardConfig.IPWindow,
		IPMaxAttempts:       guardConfig.IPMaxAttempts,
		UsernameWindow:      guardConfig.UsernameWindow,
		UsernameMaxAttempts: guardConfig.UsernameMaxAttempts,
		BackoffInitial:      guardConfig.BackoffInitial,
		BackoffMax:          guardConfig.BackoffMax,
		LockDuration:        guardConfig.LockDuration,
		MaxEntries:          guardConfig.MaxEntries,
	})
	if err != nil {
		return nil, fmt.Errorf("build login guard: %w", err)
	}
	return auth.NewService(auth.NewRepository(database.GORM), tokens, loginGuard)
}
