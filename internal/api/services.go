package api

import (
	"path/filepath"
	"time"

	"github.com/odvcencio/orchard/internal/database"
	"github.com/odvcencio/orchard/internal/jobs"
	"github.com/odvcencio/orchard/internal/service"
)

// Services holds all application-layer service instances used by the Server.
type Services struct {
	Repo            *service.RepoService
	Browse          *service.BrowseService
	Release         *service.ReleaseService
	Highlight       *service.HighlightService
	HLCache         *service.HighlightCache
	CodeIntel       *service.CodeIntelService
	Lineage         *service.EntityLineageService
	Diff            *service.DiffService
	PR              *service.PRService
	Issue           *service.IssueService
	Webhook         *service.WebhookService
	WebhookWorker   *service.WebhookWorker
	PushMirror      *service.PushMirrorService
	Notify          *service.NotificationService
	Edit            *service.EditService
	OpJobs          *service.OpJobStore
	IndexQueue      *jobs.Queue
	GrammarRegistry *service.GrammarRegistry
}

// BuildServices constructs and wires all application services.
func BuildServices(db database.DB, repoSvc *service.RepoService, opts ServerOptions) *Services {
	highlightSvc := service.NewHighlightService()
	hlCache := service.NewHighlightCache(filepath.Join(repoSvc.StoragePath(), ".highlight_cache"))
	browseSvc := service.NewBrowseServiceWithHighlighting(repoSvc, highlightSvc, hlCache)
	releaseSvc := service.NewReleaseService(db, repoSvc, browseSvc)
	lineageSvc := service.NewEntityLineageService(db)
	diffSvc := service.NewDiffService(repoSvc, browseSvc, db, lineageSvc)
	prSvc := service.NewPRService(db, repoSvc, browseSvc)
	issueSvc := service.NewIssueService(db)
	webhookSvc := service.NewWebhookService(db)
	if opts.AllowPrivateOutbound {
		webhookSvc.SetAllowPrivateOutbound(true)
	}
	_ = webhookSvc.InitPQCKey(filepath.Join(repoSvc.StoragePath(), ".orchard_webhook_pqc.pem"))
	webhookWorker := service.NewWebhookWorkerWithService(db, webhookSvc)
	pushMirrorSvc := service.NewPushMirrorService(db, repoSvc)
	if opts.MirrorEncryptionKey != "" {
		pushMirrorSvc.SetEncryptionSecret(opts.MirrorEncryptionKey)
	}
	if opts.AllowPrivateOutbound {
		pushMirrorSvc.SetAllowPrivateOutbound(true)
	}
	notifySvc := service.NewNotificationService(db)
	codeIntelSvc := service.NewCodeIntelService(db, repoSvc, browseSvc)
	opJobStore := service.NewOpJobStore(10 * time.Minute)
	editSvc := service.NewEditService(opJobStore)
	indexQueue := jobs.NewQueue(db, jobs.QueueOptions{})
	grammarRegistry := service.NewGrammarRegistry(browseSvc, repoSvc.StoragePath())

	// Late-binding: wire cross-service dependencies.
	prSvc.SetCodeIntelService(codeIntelSvc)
	prSvc.SetLineageService(lineageSvc)
	highlightSvc.SetGrammarRegistry(grammarRegistry)

	return &Services{
		Repo:            repoSvc,
		Browse:          browseSvc,
		Release:         releaseSvc,
		Highlight:       highlightSvc,
		HLCache:         hlCache,
		CodeIntel:       codeIntelSvc,
		Lineage:         lineageSvc,
		Diff:            diffSvc,
		PR:              prSvc,
		Issue:           issueSvc,
		Webhook:         webhookSvc,
		WebhookWorker:   webhookWorker,
		PushMirror:      pushMirrorSvc,
		Notify:          notifySvc,
		Edit:            editSvc,
		OpJobs:          opJobStore,
		IndexQueue:      indexQueue,
		GrammarRegistry: grammarRegistry,
	}
}
