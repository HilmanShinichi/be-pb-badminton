package mabar

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/pb-kecebong/backend/internal/httpx"
)

type Notifier interface {
	Enabled() bool
	SendHTML(msg string)
}

type Service struct {
	db           *pgxpool.Pool
	notifier     Notifier
	publicAppURL string
}

func NewService(db *pgxpool.Pool) *Service { return &Service{db: db} }

func NewServiceWithNotifier(db *pgxpool.Pool, notifier Notifier, publicAppURL string) *Service {
	return &Service{
		db:           db,
		notifier:     notifier,
		publicAppURL: strings.TrimRight(strings.TrimSpace(publicAppURL), "/"),
	}
}

func v64(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func vDefInt(p *int, def int) int {
	if p == nil {
		return def
	}
	return *p
}

type Session struct {
	ID                         string  `json:"id"`
	Type                       string  `json:"type"`
	PeriodID                   *string `json:"period_id"`
	PeriodName                 *string `json:"period_name"`
	VenueID                    *string `json:"venue_id"`
	VenueName                  *string `json:"venue_name"`
	Date                       string  `json:"date"`
	StartTime                  *string `json:"start_time"`
	EndTime                    *string `json:"end_time"`
	DurationMinutes            *int    `json:"duration_minutes"`
	Description                *string `json:"description"`
	VenueDescription           *string `json:"venue_description"`
	CourtCost                  int64   `json:"court_cost"`
	PricingMode                *string `json:"pricing_mode"`
	ShuttlecockPrice           int64   `json:"shuttlecock_price"`
	ShuttlePackPrice           int64   `json:"shuttle_pack_price"`
	ShuttleUnitsPerPack        int     `json:"shuttle_units_per_pack"`
	Status                     string  `json:"status"`
	RegistrationOpensAt        *string `json:"registration_opens_at"`
	MemberRegistrationClosesAt *string `json:"member_registration_closes_at"`
	RegistrationClosesAt       *string `json:"registration_closes_at"`
	MaxMembers                 int     `json:"max_members"`
	MaxNonMembers              int     `json:"max_non_members"`
	MaxWaitingList             int     `json:"max_waiting_list"`
	AdminNote                  *string `json:"admin_note"`
	CreatedAt                  string  `json:"created_at"`
	ViewCount                  int64   `json:"view_count"`
}

type sessionInput struct {
	Type                       *string `json:"type"`
	PeriodID                   *string `json:"period_id"`
	VenueID                    *string `json:"venue_id"`
	Date                       *string `json:"date"`
	StartTime                  *string `json:"start_time"`
	EndTime                    *string `json:"end_time"`
	Description                *string `json:"description"`
	VenueDescription           *string `json:"venue_description"`
	CourtCost                  *int64  `json:"court_cost"`
	PricingMode                *string `json:"pricing_mode"`
	ShuttlecockPrice           *int64  `json:"shuttlecock_price"`
	ShuttlePackPrice           *int64  `json:"shuttle_pack_price"`
	ShuttleUnitsPerPack        *int    `json:"shuttle_units_per_pack"`
	Status                     *string `json:"status"`
	RegistrationOpensAt        *string `json:"registration_opens_at"`
	MemberRegistrationClosesAt *string `json:"member_registration_closes_at"`
	RegistrationClosesAt       *string `json:"registration_closes_at"`
	MaxMembers                 *int    `json:"max_members"`
	MaxNonMembers              *int    `json:"max_non_members"`
	MaxWaitingList             *int    `json:"max_waiting_list"`
	AdminNote                  *string `json:"admin_note"`
}

const sessionCols = `s.id::text, s.type, s.period_id::text, p.name, s.venue_id::text, v.name,
	s.date::text, s.start_time::text, s.end_time::text, s.duration_minutes, s.description,
	s.venue_description, s.court_cost, s.pricing_mode, s.shuttlecock_price,
	s.shuttle_pack_price, s.shuttle_units_per_pack, s.status, s.registration_opens_at::text,
	s.member_registration_closes_at::text, s.registration_closes_at::text,
	s.max_members, s.max_non_members, s.max_waiting_list, s.admin_note, s.created_at::text,
	s.view_count`

func scanSession(row pgx.Row) (Session, error) {
	var s Session
	err := row.Scan(&s.ID, &s.Type, &s.PeriodID, &s.PeriodName, &s.VenueID, &s.VenueName,
		&s.Date, &s.StartTime, &s.EndTime, &s.DurationMinutes, &s.Description,
		&s.VenueDescription, &s.CourtCost, &s.PricingMode, &s.ShuttlecockPrice,
		&s.ShuttlePackPrice, &s.ShuttleUnitsPerPack, &s.Status, &s.RegistrationOpensAt,
		&s.MemberRegistrationClosesAt, &s.RegistrationClosesAt,
		&s.MaxMembers, &s.MaxNonMembers, &s.MaxWaitingList, &s.AdminNote, &s.CreatedAt, &s.ViewCount)
	return s, err
}

func (in sessionInput) validate() error {
	if in.Type == nil || !map[string]bool{"PERIOD": true, "DAILY_EVENT": true}[*in.Type] {
		return httpx.Unprocessable("Session type must be PERIOD or DAILY_EVENT.")
	}
	if in.Date == nil {
		return httpx.Unprocessable("Date is required.")
	}
	if _, err := time.Parse("2006-01-02", *in.Date); err != nil {
		return httpx.Unprocessable("Date must use YYYY-MM-DD format.")
	}
	if *in.Type == "PERIOD" && (in.PeriodID == nil || *in.PeriodID == "") {
		return httpx.Unprocessable("PERIOD sessions must belong to a period.")
	}
	if *in.Type == "DAILY_EVENT" && (in.VenueDescription == nil || strings.TrimSpace(*in.VenueDescription) == "") {
		return httpx.Unprocessable("Venue/court description is required for daily/event sessions.")
	}
	if in.CourtCost != nil && *in.CourtCost < 0 {
		return httpx.Unprocessable("Court cost must not be negative.")
	}
	if in.ShuttlecockPrice != nil && *in.ShuttlecockPrice < 0 {
		return httpx.Unprocessable("Shuttlecock price must not be negative.")
	}
	if in.ShuttlePackPrice != nil && *in.ShuttlePackPrice < 0 {
		return httpx.Unprocessable("Shuttle pack price must not be negative.")
	}
	if in.ShuttleUnitsPerPack != nil && *in.ShuttleUnitsPerPack <= 0 {
		return httpx.Unprocessable("Shuttle units per pack must be greater than 0.")
	}
	return nil
}

// dupSessionErr is the shared 409 for "this period already has a session on
// that date" — one session per period per date is a hard rule (migration 0028).
func dupSessionErr() error {
	return httpx.Conflict("SESSION_EXISTS", "This period already has a session on that date.")
}

// isUniqueViolation reports a Postgres unique-constraint violation (SQLSTATE
// 23505), i.e. two writes racing past the app-level check for the same
// period + date.
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// periodDateTaken reports whether the period already owns a session on the
// given date (excluding the session being updated).
func (s *Service) periodDateTaken(ctx context.Context, periodID, date, excludeID string) bool {
	var taken bool
	q := `SELECT EXISTS (SELECT 1 FROM mabar_sessions WHERE period_id = $1 AND date = $2`
	args := []any{periodID, date}
	if excludeID != "" {
		q += ` AND id <> $3`
		args = append(args, excludeID)
	}
	q += `)`
	if err := s.db.QueryRow(ctx, q, args...).Scan(&taken); err != nil {
		return false
	}
	return taken
}

// PaginatedSessions is the envelope returned when the caller sends page or
// page_size. Without those params List keeps returning a plain array.
type PaginatedSessions struct {
	Items      []Session `json:"items"`
	Page       int       `json:"page"`
	PageSize   int       `json:"page_size"`
	Total      int       `json:"total"`
	TotalPages int       `json:"total_pages"`
}

func (s *Service) List(c *fiber.Ctx) error {
	where := ` WHERE 1=1`
	args := []any{}
	add := func(clause string, val any) {
		args = append(args, val)
		where += clause + strconv.Itoa(len(args))
	}
	if t := c.Query("type"); t != "" {
		add(` AND s.type = $`, t)
	}
	if pid := c.Query("period_id"); pid != "" {
		add(` AND s.period_id = $`, pid)
	}
	if from := c.Query("from"); from != "" {
		add(` AND s.date >= $`, from)
	}
	if to := c.Query("to"); to != "" {
		add(` AND s.date <= $`, to)
	}

	joins := ` FROM mabar_sessions s
		LEFT JOIN membership_periods p ON p.id = s.period_id
		LEFT JOIN venues v ON v.id = s.venue_id`

	// No paging params: keep the legacy array response (public schedule, dropdowns).
	if c.Query("page") == "" && c.Query("page_size") == "" {
		rows, err := s.db.Query(c.Context(),
			`SELECT `+sessionCols+joins+where+` ORDER BY s.date DESC, s.id DESC LIMIT 100`, args...)
		if err != nil {
			return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not load sessions.")
		}
		defer rows.Close()
		sessions := []Session{}
		for rows.Next() {
			if sess, err := scanSession(rows); err == nil {
				sessions = append(sessions, sess)
			}
		}
		return httpx.OK(c, http.StatusOK, sessions)
	}

	// Paged mode: page is 1-based; page_size defaults to 10 and caps at 100.
	page := 1
	if v, err := strconv.Atoi(c.Query("page")); err == nil && v > 0 {
		page = v
	}
	pageSize := 10
	if v, err := strconv.Atoi(c.Query("page_size")); err == nil && v > 0 {
		pageSize = v
	}
	if pageSize > 100 {
		pageSize = 100
	}

	var total int
	if err := s.db.QueryRow(c.Context(), `SELECT COUNT(*)`+joins+where, args...).Scan(&total); err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not load sessions.")
	}
	totalPages := 0
	if total > 0 {
		totalPages = (total + pageSize - 1) / pageSize
	}
	// Clamp out-of-range pages so the last page still returns rows.
	if totalPages > 0 && page > totalPages {
		page = totalPages
	}
	offset := (page - 1) * pageSize
	listArgs := append(append([]any{}, args...), pageSize, offset)
	limitPH := `$` + strconv.Itoa(len(listArgs)-1)
	offsetPH := `$` + strconv.Itoa(len(listArgs))
	rows, err := s.db.Query(c.Context(),
		`SELECT `+sessionCols+joins+where+` ORDER BY s.date DESC, s.id DESC LIMIT `+limitPH+` OFFSET `+offsetPH, listArgs...)
	if err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not load sessions.")
	}
	defer rows.Close()
	sessions := []Session{}
	for rows.Next() {
		if sess, err := scanSession(rows); err == nil {
			sessions = append(sessions, sess)
		}
	}
	return httpx.OK(c, http.StatusOK, PaginatedSessions{
		Items: sessions, Page: page, PageSize: pageSize, Total: total, TotalPages: totalPages,
	})
}

func (s *Service) fetch(ctx context.Context, id string) (Session, error) {
	if _, err := uuid.Parse(id); err != nil {
		return Session{}, httpx.BadRequest("BAD_REQUEST", "Invalid session ID.")
	}
	sess, err := scanSession(s.db.QueryRow(ctx,
		`SELECT `+sessionCols+` FROM mabar_sessions s
		 LEFT JOIN membership_periods p ON p.id = s.period_id
		 LEFT JOIN venues v ON v.id = s.venue_id WHERE s.id = $1`, id))
	if err != nil {
		return Session{}, httpx.NotFound("Session not found.")
	}
	return sess, nil
}

func (s *Service) Get(c *fiber.Ctx) error {
	sess, err := s.fetch(c.Context(), c.Params("id"))
	if err != nil {
		return httpx.WriteAppError(c, err)
	}
	return httpx.OK(c, http.StatusOK, sess)
}

// RecordView increments the page view counter once per tab visit.
func (s *Service) RecordView(c *fiber.Ctx) error {
	id := c.Params("id")
	if _, err := uuid.Parse(id); err != nil {
		return httpx.WriteAppError(c, httpx.BadRequest("BAD_REQUEST", "Invalid session ID."))
	}
	var count int64
	err := s.db.QueryRow(c.Context(),
		`UPDATE mabar_sessions SET view_count = view_count + 1 WHERE id = $1 RETURNING view_count`, id).Scan(&count)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.WriteAppError(c, httpx.NotFound("Session not found."))
		}
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not record view.")
	}
	return httpx.OK(c, http.StatusOK, map[string]any{"view_count": count})
}

// sessionOnDateExists reports whether the period already has a session on
// that date. The form (and any API client) can otherwise create the same
// date twice, and two open plays on one day silently split the attendance.
// excludeID skips the row being updated so an edit that keeps its own date
// passes. A nil period (daily/event session) is never a duplicate: those
// are standalone and have no period calendar to clash with.
func (s *Service) sessionOnDateExists(ctx context.Context, periodID, date, excludeID string) (bool, error) {
	if periodID == "" {
		return false, nil
	}
	// Bind excludeID only when present: an empty string sent as $3::uuid is
	// invalid input for the uuid type (''::uuid), which fails the whole check.
	q := `SELECT EXISTS (
		SELECT 1 FROM mabar_sessions
		WHERE period_id = $1 AND date = $2::date`
	args := []any{periodID, date}
	if excludeID != "" {
		q += ` AND id <> $3::uuid`
		args = append(args, excludeID)
	}
	q += `)`
	var exists bool
	err := s.db.QueryRow(ctx, q, args...).Scan(&exists)
	return exists, err
}

func (s *Service) Create(c *fiber.Ctx) error {
	var in sessionInput
	if err := httpx.Decode(c, &in); err != nil {
		return httpx.Err(c, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body.")
	}
	if err := in.validate(); err != nil {
		return httpx.WriteAppError(c, err)
	}
	if in.PeriodID != nil {
		var status string
		if err := s.db.QueryRow(c.Context(),
			`SELECT status FROM membership_periods WHERE id = $1`, *in.PeriodID).Scan(&status); err != nil {
			return httpx.WriteAppError(c, httpx.NotFound("Period not found."))
		}
		if status == "COMPLETED" {
			return httpx.WriteAppError(c, httpx.Conflict("PERIOD_COMPLETED", "Period is completed and cannot be changed."))
		}
		if *in.PeriodID != "" && s.periodDateTaken(c.Context(), *in.PeriodID, *in.Date, "") {
			return httpx.WriteAppError(c, dupSessionErr())
		}
	}
	// One period runs one session per date. Refuse the second create instead
	// of silently ending up with two open plays sharing a day.
	if in.PeriodID != nil {
		dup, err := s.sessionOnDateExists(c.Context(), *in.PeriodID, *in.Date, "")
		if err != nil {
			return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not check the period schedule.")
		}
		if dup {
			return httpx.WriteAppError(c, httpx.Conflict("SESSION_DATE_EXISTS",
				"This period already has a session on that date. Open or delete it instead of creating a second one."))
		}
	}
	var newID string
	tx, err := s.db.Begin(c.Context())
	if err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not save session.")
	}
	defer tx.Rollback(c.Context())
	err = tx.QueryRow(c.Context(), `
		INSERT INTO mabar_sessions
		(id, type, period_id, venue_id, date, start_time, end_time, duration_minutes,
		 description, venue_description, court_cost, pricing_mode, shuttlecock_price,
		 shuttle_pack_price, shuttle_units_per_pack, registration_opens_at,
		 member_registration_closes_at, registration_closes_at,
		 max_members, max_non_members, max_waiting_list, admin_note)
		VALUES (gen_random_uuid(), $1, $2, $3, $4, $5::time, $6::time,
		 CASE WHEN $5::time IS NOT NULL AND $6::time IS NOT NULL
		      THEN (EXTRACT(EPOCH FROM ($6::time - $5::time)) / 60)::int ELSE NULL END,
		 $7, $8, $9, $10, $11, $12, $13, $14::timestamptz, $15::timestamptz, $16::timestamptz,
		 $17, $18, $19, $20)
		RETURNING id::text`,
		*in.Type, in.PeriodID, in.VenueID, *in.Date, in.StartTime, in.EndTime,
		in.Description, in.VenueDescription, v64(in.CourtCost), in.PricingMode, v64(in.ShuttlecockPrice),
		v64(in.ShuttlePackPrice), vDefInt(in.ShuttleUnitsPerPack, 12), in.RegistrationOpensAt,
		in.MemberRegistrationClosesAt, in.RegistrationClosesAt,
		vDefInt(in.MaxMembers, 20), vDefInt(in.MaxNonMembers, 18), vDefInt(in.MaxWaitingList, 3), in.AdminNote).Scan(&newID)
	if err != nil {
		if isUniqueViolation(err) {
			return httpx.WriteAppError(c, dupSessionErr())
		}
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not save session.")
	}
	// Period sessions start with every active member already added with NOT_LISTED status —
	// they can confirm attendance or change status via open play registration.
	if in.PeriodID != nil {
		if _, err := tx.Exec(c.Context(), `
			INSERT INTO attendances (id, session_id, player_id, status, is_member)
			SELECT gen_random_uuid(), $1, m.player_id, 'NOT_LISTED', true
			FROM memberships m
			JOIN players pl ON pl.id = m.player_id
			WHERE m.period_id = $2 AND m.status <> 'WITHDRAWN' AND pl.status <> 'ARCHIVED'`,
			newID, *in.PeriodID); err != nil {
			return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not save session.")
		}
	}
	if err := tx.Commit(c.Context()); err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not save session.")
	}
	sess, _ := s.fetch(c.Context(), newID)
	return httpx.OK(c, http.StatusCreated, sess)
}

func (s *Service) Update(c *fiber.Ctx) error {
	id := c.Params("id")
	var in sessionInput
	if err := httpx.Decode(c, &in); err != nil {
		return httpx.Err(c, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body.")
	}
	if err := in.validate(); err != nil {
		return httpx.WriteAppError(c, err)
	}
	// Moving a session onto a date the period already uses would recreate the
	// duplicate through the edit form, so the same guard applies here.
	if in.PeriodID != nil {
		dup, err := s.sessionOnDateExists(c.Context(), *in.PeriodID, *in.Date, id)
		if err != nil {
			return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not check the period schedule.")
		}
		if dup {
			return httpx.WriteAppError(c, httpx.Conflict("SESSION_DATE_EXISTS",
				"This period already has a session on that date. Open or delete it instead of moving this one onto it."))
		}
	}
	tag, err := s.db.Exec(c.Context(), `
		UPDATE mabar_sessions SET
		 type = $2, period_id = $3, venue_id = $4, date = $5, start_time = $6::time, end_time = $7::time,
		 duration_minutes = CASE WHEN $6::time IS NOT NULL AND $7::time IS NOT NULL
		      THEN (EXTRACT(EPOCH FROM ($7::time - $6::time)) / 60)::int ELSE NULL END,
		 description = $8, venue_description = $9, court_cost = $10,
		 pricing_mode = $11, shuttlecock_price = $12,
		 shuttle_pack_price = $13, shuttle_units_per_pack = $14,
		 registration_opens_at = $15::timestamptz,
		 member_registration_closes_at = $16::timestamptz,
		 registration_closes_at = $17::timestamptz,
		 max_members = $18, max_non_members = $19, max_waiting_list = $20,
		 updated_at = now()
		WHERE id = $1`,
		id, *in.Type, in.PeriodID, in.VenueID, *in.Date, in.StartTime, in.EndTime,
		in.Description, in.VenueDescription, v64(in.CourtCost), in.PricingMode, v64(in.ShuttlecockPrice),
		v64(in.ShuttlePackPrice), vDefInt(in.ShuttleUnitsPerPack, 12),
		in.RegistrationOpensAt, in.MemberRegistrationClosesAt, in.RegistrationClosesAt,
		vDefInt(in.MaxMembers, 20), vDefInt(in.MaxNonMembers, 18), vDefInt(in.MaxWaitingList, 3))
	if err != nil {
		if isUniqueViolation(err) {
			return httpx.WriteAppError(c, dupSessionErr())
		}
		return httpx.Err(c, http.StatusNotFound, "NOT_FOUND", "Session not found.")
	}
	if tag.RowsAffected() == 0 {
		return httpx.Err(c, http.StatusNotFound, "NOT_FOUND", "Session not found.")
	}

	// AUTO-FILL: After updating slots, promote waiting list players if slots are now available
	// Run synchronously to ensure it completes before response
	s.autoFillFromWaitingList(c.Context(), id)

	sess, _ := s.fetch(c.Context(), id)
	return httpx.OK(c, http.StatusOK, sess)
}

type noteInput struct {
	AdminNote *string `json:"admin_note"`
}

func (s *Service) UpdateNote(c *fiber.Ctx) error {
	id := c.Params("id")
	if _, err := uuid.Parse(id); err != nil {
		return httpx.BadRequest("BAD_REQUEST", "Invalid session ID.")
	}
	var in noteInput
	if err := httpx.Decode(c, &in); err != nil {
		return httpx.Err(c, http.StatusBadRequest, "BAD_REQUEST", "Invalid request body.")
	}
	var normalized *string
	if in.AdminNote != nil {
		trimmed := strings.TrimSpace(*in.AdminNote)
		if trimmed != "" {
			normalized = &trimmed
		}
	}
	tag, err := s.db.Exec(c.Context(), `
		UPDATE mabar_sessions
		SET admin_note = $2, updated_at = now()
		WHERE id = $1`, id, normalized)
	if err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not update admin note.")
	}
	if tag.RowsAffected() == 0 {
		return httpx.Err(c, http.StatusNotFound, "NOT_FOUND", "Session not found.")
	}
	sess, _ := s.fetch(c.Context(), id)
	return httpx.OK(c, http.StatusOK, sess)
}

// Delete refuses when matches or financial records exist, unless
// ?force=true explicitly confirms wiping the whole session history
// (matches, attendance, simple recap, bills, payments, stock usage and
// session-scoped money records). PRD §50.
func (s *Service) Delete(c *fiber.Ctx) error {
	id := c.Params("id")
	var matches, revs int
	_ = s.db.QueryRow(c.Context(), `SELECT COUNT(*) FROM matches WHERE session_id = $1`, id).Scan(&matches)
	_ = s.db.QueryRow(c.Context(), `SELECT COUNT(*) FROM revenues WHERE session_id = $1`, id).Scan(&revs)
	if (matches > 0 || revs > 0) && c.Query("force") != "true" {
		return httpx.WriteAppError(c, httpx.Conflict("SESSION_HAS_HISTORY", "Session already has matches or transactions. Delete with force to wipe its history."))
	}
	tx, err := s.db.Begin(c.Context())
	if err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not delete session.")
	}
	defer tx.Rollback(c.Context())
	for _, q := range []string{
		`DELETE FROM payments WHERE bill_id IN (SELECT id FROM player_bills WHERE session_id = $1)`,
		`DELETE FROM player_bills WHERE session_id = $1`,
		`DELETE FROM shuttlecock_transactions WHERE session_id = $1`,
		`DELETE FROM matches WHERE session_id = $1`,
		`DELETE FROM attendances WHERE session_id = $1`,
		`DELETE FROM session_player_stats WHERE session_id = $1`,
		`DELETE FROM revenues WHERE session_id = $1`,
		`DELETE FROM expenses WHERE session_id = $1`,
	} {
		if _, err := tx.Exec(c.Context(), q, id); err != nil {
			return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not delete session.")
		}
	}
	tag, err := tx.Exec(c.Context(), `DELETE FROM mabar_sessions WHERE id = $1`, id)
	if err != nil || tag.RowsAffected() == 0 {
		return httpx.Err(c, http.StatusNotFound, "NOT_FOUND", "Session not found.")
	}
	if err := tx.Commit(c.Context()); err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not delete session.")
	}
	return httpx.OK(c, http.StatusOK, map[string]any{"ok": true})
}
