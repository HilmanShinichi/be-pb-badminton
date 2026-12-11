package httpapi

import (
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/cors"
	"github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/gofiber/fiber/v2/middleware/requestid"

	"github.com/pb-kecebong/backend/internal/config"
	"github.com/pb-kecebong/backend/internal/httpx"
	"github.com/pb-kecebong/backend/internal/modules/auth"
	"github.com/pb-kecebong/backend/internal/modules/dashboard"
	financemod "github.com/pb-kecebong/backend/internal/modules/finance"
	"github.com/pb-kecebong/backend/internal/modules/inventory"
	"github.com/pb-kecebong/backend/internal/modules/mabar"
	"github.com/pb-kecebong/backend/internal/modules/matchmaker"
	"github.com/pb-kecebong/backend/internal/modules/openplay"
	"github.com/pb-kecebong/backend/internal/modules/period"
	"github.com/pb-kecebong/backend/internal/modules/player"
	"github.com/pb-kecebong/backend/internal/modules/report"
	"github.com/pb-kecebong/backend/internal/modules/simulator"
	"github.com/pb-kecebong/backend/internal/modules/venue"
)

type Dependencies struct {
	Auth       *auth.Service
	Dashboard  *dashboard.Service
	Finance    *financemod.Service
	Inventory  *inventory.Service
	Mabar      *mabar.Service
	MatchMaker *matchmaker.Service
	OpenPlay   *openplay.Service
	Period     *period.Service
	Player     *player.Service
	Report     *report.Service
	Venue      *venue.Service
}

func NewRouter(deps Dependencies, cfg config.Config) *fiber.App {
	app := fiber.New(fiber.Config{
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	})
	app.Use(requestid.New())
	app.Use(recover.New())
	app.Use(cors.New(cors.Config{
		AllowOrigins:     strings.Join(strings.Split(cfg.CORSOrigins, ","), ","),
		AllowMethods:     "GET,POST,PATCH,DELETE,OPTIONS",
		AllowHeaders:     "Authorization,Content-Type",
		AllowCredentials: true,
	}))

	app.Get("/healthz", func(c *fiber.Ctx) error {
		return c.SendString("ok")
	})
	// Deploy check: no auth, no DB. Bump BuildTag in the same commit as a fix.
	app.Get("/version", Version)

	// Serve locally uploaded files if S3 is not configured
	app.Static("/uploads", cfg.UploadDir)

	v1 := app.Group("/api/v1")
	v1.Post("/auth/login", deps.Auth.Login)

	// Public live view: no token needed, read-only.
	v1.Get("/public/match-events", deps.MatchMaker.PublicEvents)
	v1.Get("/public/match-events/:id", deps.MatchMaker.PublicEvent)
	v1.Get("/public/schedule", deps.Mabar.List)

	// Public period registration & member payments: no token needed.
	v1.Get("/public/periods", deps.Period.ListOpenRegistrationPeriods)
	v1.Get("/public/periods/:id/registration", deps.Period.GetRegistrationInfo)
	v1.Post("/public/periods/:id/payments", deps.Period.InitiatePayment)
	v1.Get("/public/payments/:id", deps.Period.GetPayment)
	v1.Post("/public/payments/:id/proof", deps.Period.SubmitPaymentProof)

	// Public mabar / open play registration & cancellation: no token needed.
	v1.Get("/public/mabar/:id/registration", deps.Mabar.GetRegistrationInfo)
	v1.Post("/public/mabar/:id/register", deps.Mabar.RegisterOpenPlay)
	v1.Post("/public/mabar/:id/cancel", deps.Mabar.SubmitCancellation)
	v1.Post("/public/mabar/:id/absent", deps.Mabar.MarkMemberAbsent)
	v1.Post("/public/mabar/:id/view", deps.Mabar.RecordView)

	// Public open play sessions: no token needed, read-only.
	v1.Get("/public/open-play", deps.OpenPlay.ListSessions)
	v1.Get("/public/open-play/:id", deps.OpenPlay.GetSession)
	v1.Get("/public/open-play/:id/participants", deps.OpenPlay.GetParticipants)

	authed := v1.Group("", httpx.RequireAuth(cfg.JWTSecret))
	authed.Get("/auth/me", deps.Auth.Me)
	authed.Patch("/auth/password", deps.Auth.ChangePassword)
	authed.Post("/auth/logout", deps.Auth.Logout)

	// User management is superadmin-only.
	usersAdmin := authed.Group("/users", httpx.RequireSuperadmin())
	usersAdmin.Get("/", deps.Auth.ListUsers)
	usersAdmin.Post("/", deps.Auth.CreateUser)
	usersAdmin.Patch("/:id", deps.Auth.UpdateUser)
	usersAdmin.Delete("/:id", deps.Auth.DeleteUser)

	authed.Get("/dashboard", httpx.RequirePerm(httpx.PermDashboard), deps.Dashboard.Get)

	// Player directory reads double as match-maker roster tooling.
	playersRead := authed.Group("/players", httpx.RequireAnyPerm(httpx.PermPlayers, httpx.PermMatchmaker))
	playersRead.Get("/", deps.Player.List)
	playersRead.Get("/:id", deps.Player.Get)
	playersWrite := authed.Group("/players", httpx.RequirePerm(httpx.PermPlayers))
	playersWrite.Post("/", deps.Player.Create)
	playersWrite.Patch("/:id", deps.Player.Update)
	playersWrite.Delete("/:id", deps.Player.Delete)

	periods := authed.Group("/periods", httpx.RequirePerm(httpx.PermPeriods))
	periods.Get("/", deps.Period.List)
	periods.Post("/", deps.Period.Create)
	periods.Get("/:id", deps.Period.Get)
	periods.Patch("/:id", deps.Period.Update)
	periods.Delete("/:id", deps.Period.Delete)
	periods.Post("/:id/complete", deps.Period.Complete)
	periods.Patch("/:id/registration-status", deps.Period.SetRegistrationStatus)
	periods.Patch("/:id/registration-notes", deps.Period.UpdateRegistrationNotes)
	periods.Get("/:id/payments", deps.Period.ListPayments)
	periods.Patch("/:id/payments/:paymentId/verify", deps.Period.VerifyPayment)
	periods.Delete("/:id/payments/:paymentId", deps.Period.DeletePayment)
	periods.Post("/:id/generate-sessions", deps.Period.GenerateSessions)
	periods.Get("/:id/members", deps.Period.ListMembers)
	periods.Post("/:id/members", deps.Period.AddMember)
	periods.Delete("/:id/members/:playerId", deps.Period.RemoveMember)
	periods.Get("/:id/summary", deps.Period.Summary)
	periods.Get("/:id/session-breakdown", deps.Period.SessionBreakdown)
	periods.Get("/:id/shuttlecock-matrix", deps.Period.ShuttlecockMatrix)
	periods.Get("/:id/attendance-matrix", deps.Period.AttendanceMatrix)

	// Session list + attendance reads double as match-maker pool tooling.
	mabarRead := authed.Group("/mabar", httpx.RequireAnyPerm(httpx.PermMabar, httpx.PermMatchmaker))
	mabarRead.Get("/", deps.Mabar.List)
	mabarRead.Get("/:id/attendance", deps.Mabar.ListAttendance)

	mabar := authed.Group("/mabar", httpx.RequirePerm(httpx.PermMabar))
	mabar.Get("/:id", deps.Mabar.Get)
	mabar.Post("/", deps.Mabar.Create)
	mabar.Patch("/:id", deps.Mabar.Update)
	mabar.Patch("/:id/note", deps.Mabar.UpdateNote)
	mabar.Delete("/:id", deps.Mabar.Delete)
	mabar.Post("/:id/attendance", deps.Mabar.SetAttendance)
	mabar.Post("/:id/fill-members", deps.Mabar.FillPeriodMembers)
	mabar.Delete("/:id/attendance/:playerId", deps.Mabar.RemoveAttendance)
	mabar.Get("/:id/attendance/stats", deps.Mabar.AttendanceStats)
	mabar.Get("/:id/matches", deps.Mabar.ListMatches)
	mabar.Post("/:id/matches", deps.Mabar.CreateMatch)
	mabar.Get("/:id/simple-stats", deps.Mabar.ListSimpleStats)
	mabar.Post("/:id/simple-stats", deps.Mabar.SaveSimpleStats)
	mabar.Post("/:id/shuttlecock-allocation", deps.Mabar.SaveAllocation)
	mabar.Get("/:id/summary", deps.Mabar.Summary)
	mabar.Get("/:id/billing", deps.Mabar.ListBilling)
	mabar.Post("/:id/billing", deps.Mabar.GenerateBilling)
	mabar.Patch("/:id/billing/:playerId", deps.Mabar.UpdateBillingStatus)
	mabar.Get("/:id/expenses", deps.Mabar.ListExpenses)
	mabar.Post("/:id/expenses", deps.Mabar.AddExpense)
	mabar.Delete("/:id/expenses/:expenseId", deps.Mabar.DeleteExpense)
	mabar.Get("/:id/cancellations", deps.Mabar.ListCancellations)
	mabar.Post("/:id/cancellations/:cancellationId/approve", deps.Mabar.ApproveCancellation)
	mabar.Post("/:id/cancellations/:cancellationId/reject", deps.Mabar.RejectCancellation)

	matches := authed.Group("/matches", httpx.RequirePerm(httpx.PermMabar))
	matches.Patch("/:id", deps.Mabar.UpdateMatch)
	matches.Delete("/:id", deps.Mabar.DeleteMatch)
	matches.Post("/:id/players", deps.Mabar.AddMatchPlayer)
	matches.Delete("/:id/players/:playerId", deps.Mabar.RemoveMatchPlayer)

	events := authed.Group("/match-events", httpx.RequirePerm(httpx.PermMatchmaker))
	events.Get("/", deps.MatchMaker.ListEvents)
	events.Post("/", deps.MatchMaker.CreateEvent)
	events.Get("/:id", deps.MatchMaker.GetEvent)
	events.Patch("/:id", deps.MatchMaker.UpdateEvent)
	events.Delete("/:id", deps.MatchMaker.DeleteEvent)
	events.Patch("/:id/counts/:player_id", deps.MatchMaker.AdjustCount)
	events.Post("/:id/generate", deps.MatchMaker.Generate)
	events.Post("/:id/generate-prompt", deps.MatchMaker.GeneratePrompt)
	events.Post("/:id/generate-manual", deps.MatchMaker.ManualGenerate)
	events.Post("/:id/players", deps.MatchMaker.AddEventPlayers)
	events.Patch("/:id/players/:player_id/left", deps.MatchMaker.SetPlayerLeft)

	genMatches := authed.Group("/generated-matches", httpx.RequirePerm(httpx.PermMatchmaker))
	genMatches.Post("/", deps.MatchMaker.CreateMatch)
	genMatches.Patch("/:id", deps.MatchMaker.UpdateMatch)
	genMatches.Delete("/:id", deps.MatchMaker.DeleteMatch)

	inv := authed.Group("/inventory/shuttlecock", httpx.RequirePerm(httpx.PermInventory))
	inv.Get("/", deps.Inventory.ListProducts)
	inv.Post("/", deps.Inventory.CreateProduct)
	inv.Patch("/:id", deps.Inventory.UpdateProduct)
	inv.Delete("/:id", deps.Inventory.DeleteProduct)
	inv.Get("/transactions", deps.Inventory.Transactions)
	inv.Post("/purchase", deps.Inventory.Purchase)
	inv.Post("/adjustment", deps.Inventory.Adjust)

	finance := authed.Group("/finance", httpx.RequirePerm(httpx.PermFinance))
	finance.Get("/summary", deps.Finance.Summary)
	finance.Get("/transactions", deps.Finance.Transactions)
	finance.Post("/revenue", deps.Finance.CreateRevenue)
	finance.Post("/expense", deps.Finance.CreateExpense)

	venues := authed.Group("/venues", httpx.RequirePerm(httpx.PermMabar))
	venues.Get("/", deps.Venue.ListVenues)
	venues.Post("/", deps.Venue.CreateVenue)
	authed.Get("/courts", httpx.RequirePerm(httpx.PermMabar), deps.Venue.ListCourts)
	authed.Post("/courts", httpx.RequirePerm(httpx.PermMabar), deps.Venue.CreateCourt)

	reports := authed.Group("/reports", httpx.RequirePerm(httpx.PermReports))
	reports.Get("/financial", deps.Report.Financial)
	reports.Get("/attendance", deps.Report.Attendance)
	reports.Get("/no-show", deps.Report.NoShow)
	reports.Get("/no-show-tracker", deps.Report.NoShowTracker)
	reports.Delete("/no-show-tracker/:attendanceId", deps.Report.DeleteNoShowIncident)
	reports.Get("/shuttlecock", deps.Report.Shuttlecock)
	reports.Get("/player-usage", deps.Report.PlayerUsage)
	reports.Get("/inactive-members", deps.Report.InactiveMembers)

	authed.Post("/simulator/period", httpx.RequirePerm(httpx.PermSimulator), simulator.RunPeriod)
	authed.Post("/simulator/daily-event", httpx.RequirePerm(httpx.PermSimulator), simulator.RunDailyEvent)

	// Open play sessions: member join (authenticated)
	openPlayMember := authed.Group("/open-play")
	openPlayMember.Post("/:id/join", deps.OpenPlay.JoinSession)
	openPlayMember.Post("/:id/participants/:participant_id/cancel", deps.OpenPlay.CancelParticipation)

	// Open play admin management
	openPlayAdmin := authed.Group("/open-play", httpx.RequirePerm(httpx.PermMabar))
	openPlayAdmin.Post("/", deps.OpenPlay.CreateSession)
	openPlayAdmin.Patch("/:id", deps.OpenPlay.UpdateSession)
	openPlayAdmin.Delete("/:id", deps.OpenPlay.DeleteSession)
	openPlayAdmin.Get("/:id/cancellations", deps.OpenPlay.GetPendingCancellations)
	openPlayAdmin.Post("/:id/cancellations/:cancellation_id/approve", deps.OpenPlay.ApproveCancellation)
	openPlayAdmin.Delete("/:id/participants/:participant_id", deps.OpenPlay.RemoveParticipant)
	openPlayAdmin.Post("/:id/link-mabar", deps.OpenPlay.LinkMabarSession)
	openPlayAdmin.Post("/:id/unlink-mabar", deps.OpenPlay.UnlinkMabarSession)
	openPlayAdmin.Post("/:id/add-player", deps.OpenPlay.AddPlayerManually)

	return app
}
