package mabar

import (
	"context"
	"fmt"
	"html"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/pb-kecebong/backend/internal/httpx"
)

type RegistrationSessionInfo struct {
	ID                         string  `json:"id"`
	Type                       string  `json:"type"`
	PeriodID                   *string `json:"period_id"`
	PeriodName                 *string `json:"period_name"`
	VenueName                  *string `json:"venue_name"`
	VenueDescription           *string `json:"venue_description"`
	Date                       string  `json:"date"`
	StartTime                  *string `json:"start_time"`
	EndTime                    *string `json:"end_time"`
	Description                *string `json:"description"`
	RegistrationOpensAt        *string `json:"registration_opens_at"`
	MemberRegistrationClosesAt *string `json:"member_registration_closes_at"`
	RegistrationClosesAt       *string `json:"registration_closes_at"`
	MaxMembers                 int     `json:"max_members"`
	MaxNonMembers              int     `json:"max_non_members"`
	MaxWaitingList             int     `json:"max_waiting_list"`
	AdminNote                  *string `json:"admin_note"`
	ServerTime                 string  `json:"server_time"`
	Status                     string  `json:"status"` // UPCOMING, MEMBER_ONLY, OPEN, CLOSED, NOT_CONFIGURED
	MemberRegistrationOpen     bool    `json:"member_registration_open"`
	NonMemberRegistrationOpen  bool    `json:"non_member_registration_open"`
	ViewCount                  int64   `json:"view_count"`
}

type RegistrationQuotas struct {
	MaxMembers              int `json:"max_members"`
	MaxNonMembers           int `json:"max_non_members"`
	EffectiveMaxNonMembers  int `json:"effective_max_non_members"`
	BonusNonMemberSlots     int `json:"bonus_non_member_slots"`
	MaxWaitingList          int `json:"max_waiting_list"`
	MemberCount             int `json:"member_count"`
	NonMemberCount          int `json:"non_member_count"`
	WaitingCount            int `json:"waiting_count"`
	AvailableMemberSlots    int `json:"available_member_slots"`
	AvailableNonMemberSlots int `json:"available_non_member_slots"`
	AvailableWaitingSlots   int `json:"available_waiting_slots"`
}

type RegistrationPeriodMember struct {
	ID               string  `json:"id"`
	Name             string  `json:"name"`
	Gender           *string `json:"gender"`
	Phone            *string `json:"phone"`
	AttendanceStatus string  `json:"attendance_status"`
	IsRegistered     bool    `json:"is_registered"`
	IsAbsent         bool    `json:"is_absent"`
	CommitmentFee    int64   `json:"commitment_fee"`
	NoShowCount      int     `json:"no_show_count"`
}

type RegistrationNonMemberPlayer struct {
	ID           string  `json:"id"`
	Name         string  `json:"name"`
	Gender       *string `json:"gender"`
	IsRegistered bool    `json:"is_registered"`
	NoShowCount  int     `json:"no_show_count"`
}

type ParticipantItem struct {
	AttendanceID string `json:"attendance_id"`
	PlayerID     string `json:"player_id"`
	PlayerName   string `json:"player_name"`
	IsMember     bool   `json:"is_member"`
	Status       string `json:"status"`
	ListedAt     string `json:"listed_at"`
}

type RegistrationParticipants struct {
	Members       []ParticipantItem `json:"members"`
	NonMembers    []ParticipantItem `json:"non_members"`
	WaitingList   []ParticipantItem `json:"waiting_list"`
	AbsentMembers []ParticipantItem `json:"absent_members"`
}

type RegistrationResponse struct {
	Session          RegistrationSessionInfo       `json:"session"`
	Quotas           RegistrationQuotas            `json:"quotas"`
	PeriodMembers    []RegistrationPeriodMember    `json:"period_members"`
	NonMemberPlayers []RegistrationNonMemberPlayer `json:"non_member_players"`
	Participants     RegistrationParticipants      `json:"participants"`
}

func computeRegistrationStatus(opensAt, memberClosesAt, closesAt *time.Time, now time.Time) string {
	if opensAt == nil || closesAt == nil {
		return "NOT_CONFIGURED"
	}
	if now.Before(*opensAt) {
		return "UPCOMING"
	}
	if now.After(*closesAt) {
		return "CLOSED"
	}
	if memberClosesAt != nil && now.Before(*memberClosesAt) {
		return "MEMBER_ONLY"
	}
	return "OPEN"
}

func isMemberDeadlinePassed(memberClosesAt *time.Time, now time.Time) bool {
	return memberClosesAt != nil && !now.Before(*memberClosesAt)
}

func computeRegistrationQuotas(
	maxMembers, maxNonMembers, maxWaitingList int,
	memberCount, nonMemberCount, waitingCount int,
	status string,
	memberClosesAt *time.Time,
	now time.Time,
) RegistrationQuotas {
	isWindowOpen := status == "MEMBER_ONLY" || status == "OPEN"
	memberClosed := isMemberDeadlinePassed(memberClosesAt, now)

	bonusNonMemberSlots := 0
	if memberClosed {
		remainingMembers := maxMembers - memberCount
		if remainingMembers > 0 {
			bonusNonMemberSlots = remainingMembers
		}
	}
	effectiveMaxNonMembers := maxNonMembers + bonusNonMemberSlots

	availMembers := maxMembers - memberCount
	if availMembers < 0 {
		availMembers = 0
	}
	if !isWindowOpen || memberClosed {
		availMembers = 0
	}

	availNonMember := effectiveMaxNonMembers - nonMemberCount
	if availNonMember < 0 {
		availNonMember = 0
	}
	if !isWindowOpen {
		availNonMember = 0
	}

	availWaiting := maxWaitingList - waitingCount
	if availWaiting < 0 {
		availWaiting = 0
	}
	if !isWindowOpen {
		availWaiting = 0
	}

	return RegistrationQuotas{
		MaxMembers:              maxMembers,
		MaxNonMembers:           maxNonMembers,
		EffectiveMaxNonMembers:  effectiveMaxNonMembers,
		BonusNonMemberSlots:     bonusNonMemberSlots,
		MaxWaitingList:          maxWaitingList,
		MemberCount:             memberCount,
		NonMemberCount:          nonMemberCount,
		WaitingCount:            waitingCount,
		AvailableMemberSlots:    availMembers,
		AvailableNonMemberSlots: availNonMember,
		AvailableWaitingSlots:   availWaiting,
	}
}

func transferMemberSlot(maxMembers, maxNonMembers int) (int, int, bool) {
	if maxMembers <= 0 {
		return maxMembers, maxNonMembers, false
	}
	return maxMembers - 1, maxNonMembers + 1, true
}

func isAbsenceEligibleAttendanceStatus(status string) bool {
	return status == "NOT_LISTED"
}

func (s *Service) GetRegistrationInfo(c *fiber.Ctx) error {
	id := c.Params("id")
	if _, err := uuid.Parse(id); err != nil {
		return httpx.BadRequest("BAD_REQUEST", "Invalid session ID.")
	}

	var sess RegistrationSessionInfo
	var opensAtStr, memberClosesAtStr, closesAtStr *string
	var opensAt, memberClosesAt, closesAt *time.Time

	err := s.db.QueryRow(c.Context(), `
		SELECT s.id::text, s.type, s.period_id::text, p.name, v.name,
		       s.venue_description, s.date::text, s.start_time::text, s.end_time::text,
		       s.description, s.admin_note, s.registration_opens_at, s.member_registration_closes_at,
		       s.registration_closes_at, s.max_members, s.max_non_members, s.max_waiting_list,
		       s.registration_opens_at::text, s.member_registration_closes_at::text, s.registration_closes_at::text,
		       s.view_count
		FROM mabar_sessions s
		LEFT JOIN membership_periods p ON p.id = s.period_id
		LEFT JOIN venues v ON v.id = s.venue_id
		WHERE s.id = $1`, id).Scan(
		&sess.ID, &sess.Type, &sess.PeriodID, &sess.PeriodName, &sess.VenueName,
		&sess.VenueDescription, &sess.Date, &sess.StartTime, &sess.EndTime,
		&sess.Description, &sess.AdminNote, &opensAt, &memberClosesAt, &closesAt,
		&sess.MaxMembers, &sess.MaxNonMembers, &sess.MaxWaitingList,
		&opensAtStr, &memberClosesAtStr, &closesAtStr, &sess.ViewCount,
	)
	if err != nil {
		if err == pgx.ErrNoRows {
			return httpx.NotFound("Session not found.")
		}
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not load session.")
	}

	now := time.Now().UTC()
	sess.ServerTime = now.Format(time.RFC3339)
	sess.RegistrationOpensAt = opensAtStr
	sess.MemberRegistrationClosesAt = memberClosesAtStr
	sess.RegistrationClosesAt = closesAtStr
	sess.Status = computeRegistrationStatus(opensAt, memberClosesAt, closesAt, now)
	isWindowOpen := sess.Status == "MEMBER_ONLY" || sess.Status == "OPEN"
	sess.MemberRegistrationOpen = isWindowOpen && !isMemberDeadlinePassed(memberClosesAt, now)
	sess.NonMemberRegistrationOpen = isWindowOpen

	// Counts
	var memberCount, nonMemberCount, waitingCount int
	_ = s.db.QueryRow(c.Context(), `
		SELECT COUNT(*) FROM attendances
		WHERE session_id = $1 AND is_member = true AND status IN ('LISTED', 'CONFIRMED', 'PRESENT')`, id).Scan(&memberCount)

	_ = s.db.QueryRow(c.Context(), `
		SELECT COUNT(*) FROM attendances
		WHERE session_id = $1 AND is_member = false AND status IN ('LISTED', 'CONFIRMED', 'PRESENT')`, id).Scan(&nonMemberCount)

	_ = s.db.QueryRow(c.Context(), `
		SELECT COUNT(*) FROM attendances
		WHERE session_id = $1 AND status = 'WAITING'`, id).Scan(&waitingCount)

	quotas := computeRegistrationQuotas(
		sess.MaxMembers,
		sess.MaxNonMembers,
		sess.MaxWaitingList,
		memberCount,
		nonMemberCount,
		waitingCount,
		sess.Status,
		memberClosesAt,
		now,
	)

	// Period members
	periodMembers := []RegistrationPeriodMember{}
	if sess.PeriodID != nil {
		rows, err := s.db.Query(c.Context(), `
			SELECT pl.id::text, pl.name, pl.gender, pl.phone, COALESCE(a.status, 'NOT_LISTED'),
			       EXISTS(SELECT 1 FROM absent ab WHERE ab.session_id = $1 AND ab.player_id = pl.id),
			       m.commitment_fee,
			       (SELECT COUNT(*) FROM attendances ns
			        WHERE ns.player_id = pl.id AND ns.status = 'NO_SHOW' AND ns.session_id <> $1)
			FROM memberships m
			JOIN players pl ON pl.id = m.player_id
			LEFT JOIN attendances a ON a.session_id = $1 AND a.player_id = pl.id
			WHERE m.period_id = $2 AND m.status <> 'WITHDRAWN' AND pl.status <> 'ARCHIVED'
			ORDER BY pl.name ASC`, id, *sess.PeriodID)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var pm RegistrationPeriodMember
				if err := rows.Scan(&pm.ID, &pm.Name, &pm.Gender, &pm.Phone, &pm.AttendanceStatus, &pm.IsAbsent, &pm.CommitmentFee, &pm.NoShowCount); err == nil {
					pm.IsRegistered = pm.AttendanceStatus == "LISTED" || pm.AttendanceStatus == "CONFIRMED" || pm.AttendanceStatus == "PRESENT" || pm.AttendanceStatus == "WAITING"
					periodMembers = append(periodMembers, pm)
				}
			}
		}
	}

	// Non-member players (all active players not holding an active commitment-fee membership in this period)
	nonMemberPlayers := []RegistrationNonMemberPlayer{}
	var nmRows pgx.Rows
	var nmErr error
	if sess.PeriodID != nil {
		nmRows, nmErr = s.db.Query(c.Context(), `
			SELECT pl.id::text, pl.name, pl.gender, COALESCE(a.status, 'NOT_LISTED'),
			       (SELECT COUNT(*) FROM attendances ns
			        WHERE ns.player_id = pl.id AND ns.status = 'NO_SHOW' AND ns.session_id <> $1)
			FROM players pl
			LEFT JOIN attendances a ON a.session_id = $1 AND a.player_id = pl.id
			WHERE pl.status <> 'ARCHIVED'
			  AND NOT EXISTS (
			      SELECT 1 FROM memberships m
			      WHERE m.period_id = $2
			        AND m.player_id = pl.id
			        AND m.status <> 'WITHDRAWN'
			        AND m.commitment_fee > 0
			  )
			ORDER BY pl.name ASC`, id, *sess.PeriodID)
	} else {
		nmRows, nmErr = s.db.Query(c.Context(), `
			SELECT pl.id::text, pl.name, pl.gender, COALESCE(a.status, 'NOT_LISTED'),
			       (SELECT COUNT(*) FROM attendances ns
			        WHERE ns.player_id = pl.id AND ns.status = 'NO_SHOW' AND ns.session_id <> $1)
			FROM players pl
			LEFT JOIN attendances a ON a.session_id = $1 AND a.player_id = pl.id
			WHERE pl.status <> 'ARCHIVED'
			ORDER BY pl.name ASC`, id)
	}
	if nmErr == nil {
		defer nmRows.Close()
		for nmRows.Next() {
			var nm RegistrationNonMemberPlayer
			var attStatus string
			if err := nmRows.Scan(&nm.ID, &nm.Name, &nm.Gender, &attStatus, &nm.NoShowCount); err == nil {
				nm.IsRegistered = attStatus == "LISTED" || attStatus == "CONFIRMED" || attStatus == "PRESENT" || attStatus == "WAITING"
				nonMemberPlayers = append(nonMemberPlayers, nm)
			}
		}
	}

	// Participants
	participants := RegistrationParticipants{
		Members:       []ParticipantItem{},
		NonMembers:    []ParticipantItem{},
		WaitingList:   []ParticipantItem{},
		AbsentMembers: []ParticipantItem{},
	}

	pRows, err := s.db.Query(c.Context(), `
		SELECT a.id::text, a.player_id::text, pl.name, a.is_member, a.status, a.listed_at::text
		FROM attendances a
		JOIN players pl ON pl.id = a.player_id
		WHERE a.session_id = $1 AND a.status IN ('LISTED', 'CONFIRMED', 'PRESENT', 'WAITING')
		ORDER BY a.listed_at ASC`, id)
	if err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not load participants.")
	}
	defer pRows.Close()
	for pRows.Next() {
		var p ParticipantItem
		if err := pRows.Scan(&p.AttendanceID, &p.PlayerID, &p.PlayerName, &p.IsMember, &p.Status, &p.ListedAt); err == nil {
			if p.Status == "WAITING" {
				participants.WaitingList = append(participants.WaitingList, p)
			} else if p.IsMember {
				participants.Members = append(participants.Members, p)
			} else {
				participants.NonMembers = append(participants.NonMembers, p)
			}
		}
	}
	if err := pRows.Err(); err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not read participants.")
	}

	absentRows, err := s.db.Query(c.Context(), `
		SELECT a.id::text, a.player_id::text, pl.name, a.is_member, a.status, a.listed_at::text
		FROM absent ab
		JOIN attendances a ON a.session_id = ab.session_id AND a.player_id = ab.player_id
		JOIN players pl ON pl.id = a.player_id
		WHERE ab.session_id = $1
		ORDER BY ab.marked_at ASC`, id)
	if err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not load absent members.")
	}
	defer absentRows.Close()
	for absentRows.Next() {
		var p ParticipantItem
		if err := absentRows.Scan(&p.AttendanceID, &p.PlayerID, &p.PlayerName, &p.IsMember, &p.Status, &p.ListedAt); err != nil {
			return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not read absent members.")
		}
		p.Status = "ABSENT"
		participants.AbsentMembers = append(participants.AbsentMembers, p)
	}
	if err := absentRows.Err(); err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not read absent members.")
	}

	return httpx.OK(c, http.StatusOK, RegistrationResponse{
		Session:          sess,
		Quotas:           quotas,
		PeriodMembers:    periodMembers,
		NonMemberPlayers: nonMemberPlayers,
		Participants:     participants,
	})
}

type openPlayRegisterInput struct {
	ParticipantType string  `json:"participant_type"` // "MEMBER" or "NON_MEMBER"
	PlayerID        *string `json:"player_id"`
	PlayerName      *string `json:"player_name"`
	Phone           *string `json:"phone"`
}

type openPlayRegisterResult struct {
	Status   string `json:"status"` // "PRESENT" or "WAITING"
	IsMember bool   `json:"is_member"`
	Message  string `json:"message"`
}

func (s *Service) RegisterOpenPlay(c *fiber.Ctx) error {
	id := c.Params("id")
	if _, err := uuid.Parse(id); err != nil {
		return httpx.BadRequest("BAD_REQUEST", "Invalid session ID.")
	}

	var in openPlayRegisterInput
	if err := httpx.Decode(c, &in); err != nil {
		return httpx.BadRequest("BAD_REQUEST", "Invalid request body.")
	}

	in.ParticipantType = strings.ToUpper(strings.TrimSpace(in.ParticipantType))
	if in.ParticipantType != "MEMBER" && in.ParticipantType != "NON_MEMBER" {
		return httpx.Unprocessable("Participant type must be MEMBER or NON_MEMBER.")
	}

	tx, err := s.db.Begin(c.Context())
	if err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not begin transaction.")
	}
	defer tx.Rollback(c.Context())

	var periodID *string
	var opensAt, memberClosesAt, closesAt *time.Time
	var maxMembers, maxNonMembers, maxWaitingList int

	err = tx.QueryRow(c.Context(), `
		SELECT period_id::text, registration_opens_at, member_registration_closes_at,
		       registration_closes_at, max_members, max_non_members, max_waiting_list
		FROM mabar_sessions
		WHERE id = $1 FOR UPDATE`, id).Scan(
		&periodID, &opensAt, &memberClosesAt, &closesAt,
		&maxMembers, &maxNonMembers, &maxWaitingList,
	)
	if err != nil {
		if err == pgx.ErrNoRows {
			return httpx.NotFound("Session not found.")
		}
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not load session.")
	}

	now := time.Now().UTC()
	status := computeRegistrationStatus(opensAt, memberClosesAt, closesAt, now)
	switch status {
	case "NOT_CONFIGURED":
		return httpx.Unprocessable("Pendaftaran belum dibuka untuk sesi ini.")
	case "UPCOMING":
		return httpx.Unprocessable("Pendaftaran belum dibuka.")
	case "CLOSED":
		return httpx.Unprocessable("Pendaftaran sudah ditutup.")
	}
	if in.ParticipantType == "MEMBER" && isMemberDeadlinePassed(memberClosesAt, now) {
		return httpx.Unprocessable("Batas waktu pendaftaran member telah berakhir. Sisa slot sekarang dibuka untuk non-member.")
	}

	var targetPlayerID string
	var isMember bool

	if in.ParticipantType == "MEMBER" {
		if in.PlayerID == nil || strings.TrimSpace(*in.PlayerID) == "" {
			return httpx.Unprocessable("Pilih pemain member.")
		}
		targetPlayerID = strings.TrimSpace(*in.PlayerID)
		if periodID == nil {
			return httpx.Unprocessable("Sesi ini bukan sesi periode.")
		}

		// Verify member is in period
		var isPeriodMember bool
		_ = tx.QueryRow(c.Context(), `
			SELECT EXISTS(
				SELECT 1 FROM memberships
				WHERE period_id = $1 AND player_id = $2 AND status <> 'WITHDRAWN'
			)`, *periodID, targetPlayerID).Scan(&isPeriodMember)
		if !isPeriodMember {
			return httpx.Unprocessable("Pemain tidak terdaftar sebagai member periode ini.")
		}
		isMember = true
	} else {
		isMember = false
		if in.PlayerID != nil && strings.TrimSpace(*in.PlayerID) != "" {
			targetPlayerID = strings.TrimSpace(*in.PlayerID)
			if _, err := uuid.Parse(targetPlayerID); err != nil {
				return httpx.Unprocessable("ID pemain tidak valid.")
			}
			var playerExists bool
			_ = tx.QueryRow(c.Context(), `
				SELECT EXISTS(SELECT 1 FROM players WHERE id = $1 AND status <> 'ARCHIVED')`,
				targetPlayerID).Scan(&playerExists)
			if !playerExists {
				return httpx.Unprocessable("Pemain tidak ditemukan.")
			}
		} else {
			if in.PlayerName == nil || strings.TrimSpace(*in.PlayerName) == "" {
				return httpx.Unprocessable("Nama pemain non-member harus diisi.")
			}
			name := strings.TrimSpace(*in.PlayerName)
			phone := ""
			if in.Phone != nil {
				phone = strings.TrimSpace(*in.Phone)
			}

			// Find existing active player or create one
			err = tx.QueryRow(c.Context(), `
				SELECT id::text FROM players
				WHERE LOWER(name) = LOWER($1) AND status <> 'ARCHIVED'
				LIMIT 1`, name).Scan(&targetPlayerID)
			if err == pgx.ErrNoRows {
				err = tx.QueryRow(c.Context(), `
					INSERT INTO players (id, name, phone, status)
					VALUES (gen_random_uuid(), $1, NULLIF($2, ''), 'ACTIVE')
					RETURNING id::text`, name, phone).Scan(&targetPlayerID)
				if err != nil {
					return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not create player.")
				}
			} else if err != nil {
				return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not lookup player.")
			}
		}

		if periodID != nil {
			var isPaidPeriodMember bool
			_ = tx.QueryRow(c.Context(), `
				SELECT EXISTS(
					SELECT 1 FROM memberships
					WHERE period_id = $1 AND player_id = $2 AND status <> 'WITHDRAWN' AND commitment_fee > 0
				)`, *periodID, targetPlayerID).Scan(&isPaidPeriodMember)
			if isPaidPeriodMember {
				return httpx.Unprocessable("Pemain terdaftar sebagai member periode ini. Silakan daftar melalui pilihan Member.")
			}
		}
	}

	if isMember {
		var alreadyAbsent bool
		if err := tx.QueryRow(c.Context(), `
			SELECT EXISTS(SELECT 1 FROM absent WHERE session_id = $1 AND player_id = $2)`,
			id, targetPlayerID).Scan(&alreadyAbsent); err != nil {
			return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not check absence status.")
		}
		if alreadyAbsent {
			return httpx.Conflict("ALREADY_ABSENT", "Member has already marked themselves absent.")
		}
	}

	// Check if already registered or in waiting list
	var currentStatus string
	var existingAttendanceID string
	err = tx.QueryRow(c.Context(), `
		SELECT id::text, status FROM attendances
		WHERE session_id = $1 AND player_id = $2`, id, targetPlayerID).Scan(&existingAttendanceID, &currentStatus)
	if err == nil {
		if currentStatus == "LISTED" || currentStatus == "CONFIRMED" || currentStatus == "PRESENT" {
			return httpx.Conflict("ALREADY_REGISTERED", "Pemain sudah terdaftar dalam sesi ini.")
		}
		if currentStatus == "WAITING" {
			return httpx.Conflict("ALREADY_WAITING", "Pemain sudah terdaftar di waiting list.")
		}
	}

	// Calculate slot availability
	var memberCount, nonMemberCount, waitingCount int
	_ = tx.QueryRow(c.Context(), `
		SELECT COUNT(*) FROM attendances
		WHERE session_id = $1 AND is_member = true AND status IN ('LISTED', 'CONFIRMED', 'PRESENT')`, id).Scan(&memberCount)
	_ = tx.QueryRow(c.Context(), `
		SELECT COUNT(*) FROM attendances
		WHERE session_id = $1 AND is_member = false AND status IN ('LISTED', 'CONFIRMED', 'PRESENT')`, id).Scan(&nonMemberCount)
	_ = tx.QueryRow(c.Context(), `
		SELECT COUNT(*) FROM attendances
		WHERE session_id = $1 AND status = 'WAITING'`, id).Scan(&waitingCount)

	quotas := computeRegistrationQuotas(
		maxMembers,
		maxNonMembers,
		maxWaitingList,
		memberCount,
		nonMemberCount,
		waitingCount,
		status,
		memberClosesAt,
		now,
	)

	var assignedStatus string
	var responseMsg string

	if isMember {
		if quotas.AvailableMemberSlots > 0 {
			assignedStatus = "PRESENT"
			responseMsg = "Pendaftaran berhasil sebagai Member."
		} else {
			// Member quota full -> check waiting list
			if quotas.AvailableWaitingSlots > 0 {
				assignedStatus = "WAITING"
				responseMsg = fmt.Sprintf("Slot member sudah penuh (%d). Anda berhasil masuk ke Waiting List.", maxMembers)
			} else {
				return httpx.Unprocessable("Slot pendaftaran dan waiting list sudah penuh.")
			}
		}
	} else {
		// Non-member uses max_non_members before member cutoff, plus any unfilled member slots after cutoff
		if quotas.AvailableNonMemberSlots > 0 {
			assignedStatus = "PRESENT"
			responseMsg = "Pendaftaran berhasil sebagai Non-Member."
		} else {
			if quotas.AvailableWaitingSlots > 0 {
				assignedStatus = "WAITING"
				responseMsg = fmt.Sprintf("Slot non-member sudah penuh (%d). Anda berhasil masuk ke Waiting List.", quotas.EffectiveMaxNonMembers)
			} else {
				return httpx.Unprocessable("Slot pendaftaran dan waiting list sudah penuh.")
			}
		}
	}

	// Update or insert attendance
	if existingAttendanceID != "" {
		_, err = tx.Exec(c.Context(), `
			UPDATE attendances SET
			  status = $1, is_member = $2, listed_at = now(), cancelled_at = NULL
			WHERE id = $3`, assignedStatus, isMember, existingAttendanceID)
	} else {
		_, err = tx.Exec(c.Context(), `
			INSERT INTO attendances (id, session_id, player_id, status, is_member, listed_at)
			VALUES (gen_random_uuid(), $1, $2, $3, $4, now())`,
			id, targetPlayerID, assignedStatus, isMember)
	}
	if err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not register attendance.")
	}

	if err := tx.Commit(c.Context()); err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not commit registration.")
	}

	s.notifyOpenPlayAsync(id, targetPlayerID, func(d openPlayNotificationData) string {
		return formatTelegramJoinMessage(d, isMember, assignedStatus)
	})

	return httpx.OK(c, http.StatusOK, openPlayRegisterResult{
		Status:   assignedStatus,
		IsMember: isMember,
		Message:  responseMsg,
	})
}

type markMemberAbsentInput struct {
	PlayerID string `json:"player_id"`
}

func (s *Service) MarkMemberAbsent(c *fiber.Ctx) error {
	sessionID := c.Params("id")
	if _, err := uuid.Parse(sessionID); err != nil {
		return httpx.WriteAppError(c, httpx.BadRequest("BAD_REQUEST", "Invalid session ID."))
	}

	var in markMemberAbsentInput
	if err := httpx.Decode(c, &in); err != nil {
		return httpx.WriteAppError(c, httpx.BadRequest("BAD_REQUEST", "Invalid request body."))
	}
	in.PlayerID = strings.TrimSpace(in.PlayerID)
	if _, err := uuid.Parse(in.PlayerID); err != nil {
		return httpx.WriteAppError(c, httpx.Unprocessable("A valid member ID is required."))
	}

	tx, err := s.db.Begin(c.Context())
	if err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not begin transaction.")
	}
	defer tx.Rollback(c.Context())

	var periodID *string
	var opensAt, memberClosesAt, closesAt *time.Time
	var maxMembers, maxNonMembers int
	err = tx.QueryRow(c.Context(), `
		SELECT period_id::text, registration_opens_at, member_registration_closes_at,
		       registration_closes_at, max_members, max_non_members
		FROM mabar_sessions
		WHERE id = $1
		FOR UPDATE`, sessionID).Scan(&periodID, &opensAt, &memberClosesAt, &closesAt, &maxMembers, &maxNonMembers)
	if err != nil {
		if err == pgx.ErrNoRows {
			return httpx.WriteAppError(c, httpx.NotFound("Session not found."))
		}
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not load session.")
	}

	now := time.Now().UTC()
	status := computeRegistrationStatus(opensAt, memberClosesAt, closesAt, now)
	if status != "MEMBER_ONLY" && status != "OPEN" {
		return httpx.WriteAppError(c, httpx.Unprocessable("Absence can only be marked while registration is open."))
	}
	if periodID == nil {
		return httpx.WriteAppError(c, httpx.Unprocessable("Only period members can mark themselves absent."))
	}

	var isPeriodMember bool
	if err := tx.QueryRow(c.Context(), `
		SELECT EXISTS(
			SELECT 1
			FROM memberships m
			JOIN players pl ON pl.id = m.player_id
			WHERE m.period_id = $1 AND m.player_id = $2
			  AND m.status <> 'WITHDRAWN' AND pl.status <> 'ARCHIVED'
		)`, *periodID, in.PlayerID).Scan(&isPeriodMember); err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not verify period membership.")
	}
	if !isPeriodMember {
		return httpx.WriteAppError(c, httpx.Unprocessable("Player is not an active member of this period."))
	}

	var attendanceID, attendanceStatus string
	var attendanceIsMember bool
	err = tx.QueryRow(c.Context(), `
		SELECT id::text, status, is_member
		FROM attendances
		WHERE session_id = $1 AND player_id = $2
		FOR UPDATE`, sessionID, in.PlayerID).Scan(&attendanceID, &attendanceStatus, &attendanceIsMember)
	attendanceExists := err == nil
	if err != nil && err != pgx.ErrNoRows {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not load member registration.")
	}
	if attendanceExists && !attendanceIsMember {
		return httpx.WriteAppError(c, httpx.Unprocessable("Member registered in the non-member quota cannot transfer a member slot."))
	}
	if attendanceExists && !isAbsenceEligibleAttendanceStatus(attendanceStatus) {
		return httpx.WriteAppError(c, httpx.Unprocessable("Only period members who have not joined this session can mark absent."))
	}

	var alreadyAbsent bool
	if err := tx.QueryRow(c.Context(), `
		SELECT EXISTS(SELECT 1 FROM absent WHERE session_id = $1 AND player_id = $2)`,
		sessionID, in.PlayerID).Scan(&alreadyAbsent); err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not check absence status.")
	}
	if alreadyAbsent {
		return httpx.WriteAppError(c, httpx.Conflict("ALREADY_ABSENT", "Member has already marked themselves absent."))
	}

	newMaxMembers, newMaxNonMembers, ok := transferMemberSlot(maxMembers, maxNonMembers)
	if !ok {
		return httpx.WriteAppError(c, httpx.Unprocessable("No member slot is available to transfer."))
	}

	if _, err := tx.Exec(c.Context(), `
		INSERT INTO absent (session_id, player_id) VALUES ($1, $2)`,
		sessionID, in.PlayerID); err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not record member absence.")
	}
	if attendanceExists {
		if _, err := tx.Exec(c.Context(), `
			UPDATE attendances
			SET status = 'ABSENT', cancelled_at = now()
			WHERE id = $1`, attendanceID); err != nil {
			return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not update member attendance.")
		}
	} else if _, err := tx.Exec(c.Context(), `
		INSERT INTO attendances (id, session_id, player_id, status, is_member, listed_at, cancelled_at)
		VALUES (gen_random_uuid(), $1, $2, 'ABSENT', true, now(), now())`,
		sessionID, in.PlayerID); err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not create member absence attendance.")
	}
	if _, err := tx.Exec(c.Context(), `
		UPDATE mabar_sessions
		SET max_members = $2, max_non_members = $3, updated_at = now()
		WHERE id = $1`, sessionID, newMaxMembers, newMaxNonMembers); err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not transfer the member slot.")
	}

	if err := tx.Commit(c.Context()); err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not commit absence.")
	}

	s.notifyOpenPlayAsync(sessionID, in.PlayerID, func(d openPlayNotificationData) string {
		return formatTelegramAbsentMessage(d)
	})

	return httpx.OK(c, http.StatusOK, fiber.Map{
		"message": "Absence recorded and one slot transferred to non-members.",
	})
}

type submitCancellationInput struct {
	PlayerID string `json:"player_id"`
	Reason   string `json:"reason"`
}

func (s *Service) SubmitCancellation(c *fiber.Ctx) error {
	id := c.Params("id")
	if _, err := uuid.Parse(id); err != nil {
		return httpx.BadRequest("BAD_REQUEST", "Invalid session ID.")
	}

	var in submitCancellationInput
	if err := httpx.Decode(c, &in); err != nil {
		return httpx.BadRequest("BAD_REQUEST", "Invalid request body.")
	}

	in.PlayerID = strings.TrimSpace(in.PlayerID)
	in.Reason = strings.TrimSpace(in.Reason)
	if in.PlayerID == "" {
		return httpx.Unprocessable("Player ID is required.")
	}
	if in.Reason == "" {
		return httpx.Unprocessable("Alasan pembatalan harus diisi.")
	}

	tx, err := s.db.Begin(c.Context())
	if err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not begin transaction.")
	}
	defer tx.Rollback(c.Context())

	var attendanceID, currentStatus string
	var isMember bool
	err = tx.QueryRow(c.Context(), `
		SELECT id::text, status, is_member FROM attendances
		WHERE session_id = $1 AND player_id = $2`, id, in.PlayerID).Scan(&attendanceID, &currentStatus, &isMember)
	if err != nil {
		if err == pgx.ErrNoRows {
			return httpx.NotFound("Pemain tidak terdaftar dalam sesi ini.")
		}
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not find attendance.")
	}

	if currentStatus != "LISTED" && currentStatus != "CONFIRMED" && currentStatus != "PRESENT" && currentStatus != "WAITING" {
		return httpx.Unprocessable("Pemain tidak dalam status terdaftar aktif atau waiting list.")
	}

	// If player is WAITING, cancellation can be approved immediately since it doesn't leave an active slot vacant
	if currentStatus == "WAITING" {
		newStatus := "CANCELLED"
		if isMember {
			newStatus = "NOT_LISTED"
		}
		_, err = tx.Exec(c.Context(), `
			UPDATE attendances SET status = $1, cancelled_at = now()
			WHERE id = $2`, newStatus, attendanceID)
		if err != nil {
			return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not cancel waiting reservation.")
		}

		_, _ = tx.Exec(c.Context(), `
			INSERT INTO mabar_cancellations (id, session_id, player_id, reason, status, admin_notes, reviewed_at)
			VALUES (gen_random_uuid(), $1, $2, $3, 'APPROVED', 'Auto-approved waiting list cancellation', now())`,
			id, in.PlayerID, in.Reason)

		if err := tx.Commit(c.Context()); err != nil {
			return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not commit.")
		}

		s.notifyOpenPlayAsync(id, in.PlayerID, func(d openPlayNotificationData) string {
			return formatTelegramCancelWaitingMessage(d, isMember, in.Reason)
		})

		return httpx.OK(c, http.StatusOK, fiber.Map{
			"message": "Pembatalan antrean waiting list berhasil.",
		})
	}

	// For active players (LISTED, CONFIRMED, PRESENT), check for pending cancellation
	var pendingExists bool
	_ = tx.QueryRow(c.Context(), `
		SELECT EXISTS(
			SELECT 1 FROM mabar_cancellations
			WHERE session_id = $1 AND player_id = $2 AND status = 'PENDING'
		)`, id, in.PlayerID).Scan(&pendingExists)
	if pendingExists {
		return httpx.Conflict("ALREADY_PENDING", "Permintaan pembatalan sudah dikirim dan sedang menunggu persetujuan admin.")
	}

	_, err = tx.Exec(c.Context(), `
		INSERT INTO mabar_cancellations (id, session_id, player_id, reason, status)
		VALUES (gen_random_uuid(), $1, $2, $3, 'PENDING')`,
		id, in.PlayerID, in.Reason)
	if err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not submit cancellation.")
	}

	if err := tx.Commit(c.Context()); err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not commit.")
	}

	s.notifyOpenPlayAsync(id, in.PlayerID, func(d openPlayNotificationData) string {
		return formatTelegramCancelPendingMessage(d, isMember, in.Reason)
	})

	return httpx.OK(c, http.StatusOK, fiber.Map{
		"message": "Pengajuan pembatalan berhasil dikirim. Menunggu verifikasi admin.",
	})
}

type CancellationItem struct {
	ID               string  `json:"id"`
	SessionID        string  `json:"session_id"`
	PlayerID         string  `json:"player_id"`
	PlayerName       string  `json:"player_name"`
	Phone            *string `json:"phone"`
	IsMember         bool    `json:"is_member"`
	AttendanceStatus string  `json:"attendance_status"`
	Reason           string  `json:"reason"`
	Status           string  `json:"status"` // PENDING, APPROVED, REJECTED
	AdminNotes       *string `json:"admin_notes"`
	ReviewedAt       *string `json:"reviewed_at"`
	CreatedAt        string  `json:"created_at"`
}

func (s *Service) ListCancellations(c *fiber.Ctx) error {
	id := c.Params("id")
	if _, err := uuid.Parse(id); err != nil {
		return httpx.BadRequest("BAD_REQUEST", "Invalid session ID.")
	}

	rows, err := s.db.Query(c.Context(), `
		SELECT c.id::text, c.session_id::text, c.player_id::text, pl.name, pl.phone,
		       COALESCE(a.is_member, false), COALESCE(a.status, 'UNKNOWN'),
		       c.reason, c.status, c.admin_notes, c.reviewed_at::text, c.created_at::text
		FROM mabar_cancellations c
		JOIN players pl ON pl.id = c.player_id
		LEFT JOIN attendances a ON a.session_id = c.session_id AND a.player_id = c.player_id
		WHERE c.session_id = $1
		ORDER BY c.created_at DESC`, id)
	if err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not load cancellations.")
	}
	defer rows.Close()

	list := []CancellationItem{}
	for rows.Next() {
		var item CancellationItem
		if err := rows.Scan(&item.ID, &item.SessionID, &item.PlayerID, &item.PlayerName, &item.Phone,
			&item.IsMember, &item.AttendanceStatus, &item.Reason, &item.Status,
			&item.AdminNotes, &item.ReviewedAt, &item.CreatedAt); err == nil {
			list = append(list, item)
		}
	}

	return httpx.OK(c, http.StatusOK, list)
}

func (s *Service) ApproveCancellation(c *fiber.Ctx) error {
	id := c.Params("id")
	cancellationID := c.Params("cancellationId")
	if _, err := uuid.Parse(id); err != nil {
		return httpx.BadRequest("BAD_REQUEST", "Invalid session ID.")
	}
	if _, err := uuid.Parse(cancellationID); err != nil {
		return httpx.BadRequest("BAD_REQUEST", "Invalid cancellation ID.")
	}

	tx, err := s.db.Begin(c.Context())
	if err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not begin transaction.")
	}
	defer tx.Rollback(c.Context())

	var playerID string
	var status string
	err = tx.QueryRow(c.Context(), `
		SELECT player_id::text, status FROM mabar_cancellations
		WHERE id = $1 AND session_id = $2 FOR UPDATE`, cancellationID, id).Scan(&playerID, &status)
	if err != nil {
		if err == pgx.ErrNoRows {
			return httpx.NotFound("Cancellation request not found.")
		}
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not load cancellation.")
	}

	if status != "PENDING" {
		return httpx.Conflict("ALREADY_REVIEWED", "Permintaan pembatalan sudah pernah diproses.")
	}

	// Update cancellation to APPROVED
	_, err = tx.Exec(c.Context(), `
		UPDATE mabar_cancellations
		SET status = 'APPROVED', reviewed_at = now(), updated_at = now()
		WHERE id = $1`, cancellationID)
	if err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not update cancellation.")
	}

	// Update attendance of cancelling player
	var isMember bool
	var attID string
	err = tx.QueryRow(c.Context(), `
		SELECT id::text, is_member FROM attendances
		WHERE session_id = $1 AND player_id = $2`, id, playerID).Scan(&attID, &isMember)
	if err == nil {
		if isMember {
			// Mark as ABSENT and transfer the member slot to non-members
			_, _ = tx.Exec(c.Context(), `
				UPDATE attendances SET status = 'ABSENT', cancelled_at = now()
				WHERE id = $1`, attID)

			_, _ = tx.Exec(c.Context(), `
				INSERT INTO absent (session_id, player_id) VALUES ($1, $2)
				ON CONFLICT DO NOTHING`, id, playerID)

			var maxMembers, maxNonMembers int
			if err := tx.QueryRow(c.Context(), `
				SELECT max_members, max_non_members FROM mabar_sessions
				WHERE id = $1 FOR UPDATE`, id).Scan(&maxMembers, &maxNonMembers); err == nil {
				if newMax, newNonMax, ok := transferMemberSlot(maxMembers, maxNonMembers); ok {
					_, _ = tx.Exec(c.Context(), `
						UPDATE mabar_sessions
						SET max_members = $2, max_non_members = $3, updated_at = now()
						WHERE id = $1`, id, newMax, newNonMax)
				}
			}
		} else {
			_, _ = tx.Exec(c.Context(), `
				UPDATE attendances SET status = 'CANCELLED', cancelled_at = now()
				WHERE id = $1`, attID)
		}
	}

	// AUTO-FILL FROM WAITING LIST
	// Find earliest player in WAITING status for this session
	var waitingAttID, waitingPlayerID, waitingPlayerName string
	err = tx.QueryRow(c.Context(), `
		SELECT a.id::text, a.player_id::text, pl.name
		FROM attendances a
		JOIN players pl ON pl.id = a.player_id
		WHERE a.session_id = $1 AND a.status = 'WAITING'
		ORDER BY a.listed_at ASC
		LIMIT 1
		FOR UPDATE OF a`, id).Scan(&waitingAttID, &waitingPlayerID, &waitingPlayerName)

	var promotedPlayer *string
	if err == nil && waitingAttID != "" {
		// Promote this player to PRESENT
		_, err = tx.Exec(c.Context(), `
			UPDATE attendances SET status = 'PRESENT', listed_at = now()
			WHERE id = $1`, waitingAttID)
		if err == nil {
			promotedPlayer = &waitingPlayerName
		}
	}

	if err := tx.Commit(c.Context()); err != nil {
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not commit approval.")
	}

	s.notifyOpenPlayAsync(id, playerID, func(d openPlayNotificationData) string {
		return formatTelegramCancelApprovedMessage(d, isMember, promotedPlayer)
	})

	resp := fiber.Map{
		"message": "Pembatalan disetujui.",
	}
	if promotedPlayer != nil {
		resp["auto_filled_player"] = *promotedPlayer
		resp["message"] = "Pembatalan disetujui. Slot kosong otomatis diisi oleh: " + *promotedPlayer
	}

	return httpx.OK(c, http.StatusOK, resp)
}

type rejectCancellationInput struct {
	AdminNotes *string `json:"admin_notes"`
}

func (s *Service) RejectCancellation(c *fiber.Ctx) error {
	id := c.Params("id")
	cancellationID := c.Params("cancellationId")
	if _, err := uuid.Parse(id); err != nil {
		return httpx.BadRequest("BAD_REQUEST", "Invalid session ID.")
	}
	if _, err := uuid.Parse(cancellationID); err != nil {
		return httpx.BadRequest("BAD_REQUEST", "Invalid cancellation ID.")
	}

	var in rejectCancellationInput
	_ = httpx.Decode(c, &in)

	var playerID string
	err := s.db.QueryRow(c.Context(), `
		UPDATE mabar_cancellations
		SET status = 'REJECTED', admin_notes = $3, reviewed_at = now(), updated_at = now()
		WHERE id = $1 AND session_id = $2 AND status = 'PENDING'
		RETURNING player_id::text`,
		cancellationID, id, in.AdminNotes).Scan(&playerID)
	if err != nil {
		if err == pgx.ErrNoRows {
			return httpx.NotFound("Cancellation request not found or already reviewed.")
		}
		return httpx.Err(c, http.StatusInternalServerError, "INTERNAL_ERROR", "Could not reject cancellation.")
	}

	var isMember bool
	_ = s.db.QueryRow(c.Context(), `
		SELECT COALESCE(is_member, false)
		FROM attendances
		WHERE session_id = $1 AND player_id = $2`, id, playerID).Scan(&isMember)

	adminNotes := ""
	if in.AdminNotes != nil {
		adminNotes = strings.TrimSpace(*in.AdminNotes)
	}
	s.notifyOpenPlayAsync(id, playerID, func(d openPlayNotificationData) string {
		return formatTelegramCancelRejectedMessage(d, isMember, adminNotes)
	})

	return httpx.OK(c, http.StatusOK, fiber.Map{
		"message": "Pembatalan ditolak.",
	})
}

type openPlayNotificationData struct {
	SessionID    string
	SessionDate  string
	PeriodName   string
	VenueName    string
	PlayerName   string
	Quotas       RegistrationQuotas
	PublicAppURL string
}

func (s *Service) notifyOpenPlayAsync(sessionID, playerID string, build func(openPlayNotificationData) string) {
	if s == nil || s.notifier == nil || !s.notifier.Enabled() {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()

		data, err := s.loadOpenPlayNotificationData(ctx, sessionID, playerID)
		if err != nil {
			log.Printf("open play notify: failed to load snapshot for session %s: %v", sessionID, err)
			return
		}
		msg := build(data)
		if strings.TrimSpace(msg) != "" {
			s.notifier.SendHTML(msg)
		}
	}()
}

func (s *Service) loadOpenPlayNotificationData(ctx context.Context, sessionID, playerID string) (openPlayNotificationData, error) {
	var data openPlayNotificationData
	data.SessionID = sessionID
	data.PublicAppURL = s.publicAppURL

	var periodName, venueName *string
	var opensAt, memberClosesAt, closesAt *time.Time
	var maxMembers, maxNonMembers, maxWaitingList int

	err := s.db.QueryRow(ctx, `
		SELECT s.date::text, p.name, v.name,
		       s.registration_opens_at, s.member_registration_closes_at, s.registration_closes_at,
		       s.max_members, s.max_non_members, s.max_waiting_list
		FROM mabar_sessions s
		LEFT JOIN membership_periods p ON p.id = s.period_id
		LEFT JOIN venues v ON v.id = s.venue_id
		WHERE s.id = $1`, sessionID).Scan(
		&data.SessionDate, &periodName, &venueName,
		&opensAt, &memberClosesAt, &closesAt,
		&maxMembers, &maxNonMembers, &maxWaitingList,
	)
	if err != nil {
		return data, err
	}
	if periodName != nil {
		data.PeriodName = *periodName
	}
	if venueName != nil {
		data.VenueName = *venueName
	}

	if err := s.db.QueryRow(ctx, `SELECT name FROM players WHERE id = $1`, playerID).Scan(&data.PlayerName); err != nil {
		data.PlayerName = "Pemain"
	}

	var memberCount, nonMemberCount, waitingCount int
	_ = s.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM attendances
		WHERE session_id = $1 AND is_member = true AND status IN ('LISTED', 'CONFIRMED', 'PRESENT')`, sessionID).Scan(&memberCount)
	_ = s.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM attendances
		WHERE session_id = $1 AND is_member = false AND status IN ('LISTED', 'CONFIRMED', 'PRESENT')`, sessionID).Scan(&nonMemberCount)
	_ = s.db.QueryRow(ctx, `
		SELECT COUNT(*) FROM attendances
		WHERE session_id = $1 AND status = 'WAITING'`, sessionID).Scan(&waitingCount)

	now := time.Now().UTC()
	status := computeRegistrationStatus(opensAt, memberClosesAt, closesAt, now)
	data.Quotas = computeRegistrationQuotas(
		maxMembers,
		maxNonMembers,
		maxWaitingList,
		memberCount,
		nonMemberCount,
		waitingCount,
		status,
		memberClosesAt,
		now,
	)

	return data, nil
}

func participantTypeLabel(isMember bool) string {
	if isMember {
		return "Member"
	}
	return "Non-Member"
}

func formatSessionHeaderLines(d openPlayNotificationData) string {
	dateLabel := d.SessionDate
	if parsed, err := time.Parse("2006-01-02", d.SessionDate); err == nil {
		months := [...]string{"Jan", "Feb", "Mar", "Apr", "Mei", "Jun", "Jul", "Agu", "Sep", "Okt", "Nov", "Des"}
		dateLabel = fmt.Sprintf("%02d %s %d", parsed.Day(), months[parsed.Month()-1], parsed.Year())
	}

	var meta []string
	if strings.TrimSpace(d.PeriodName) != "" {
		meta = append(meta, html.EscapeString(d.PeriodName))
	}
	if strings.TrimSpace(d.VenueName) != "" {
		meta = append(meta, html.EscapeString(d.VenueName))
	}

	line := fmt.Sprintf("📅 Sesi: <b>%s</b>", html.EscapeString(dateLabel))
	if len(meta) > 0 {
		line += " (" + strings.Join(meta, " · ") + ")"
	}
	return line
}

func formatQuotaSummaryLines(q RegistrationQuotas) string {
	nonMemberCap := fmt.Sprintf("%d/%d", q.NonMemberCount, q.EffectiveMaxNonMembers)
	if q.BonusNonMemberSlots > 0 {
		nonMemberCap += fmt.Sprintf(" (+%d bonus)", q.BonusNonMemberSlots)
	}
	return fmt.Sprintf(
		"📊 Kuota: Member <b>%d/%d</b> · Non-Member <b>%s</b> · Waiting <b>%d/%d</b>",
		q.MemberCount, q.MaxMembers,
		nonMemberCap,
		q.WaitingCount, q.MaxWaitingList,
	)
}

func formatSessionLinksLine(d openPlayNotificationData) string {
	base := strings.TrimRight(strings.TrimSpace(d.PublicAppURL), "/")
	if base == "" || d.SessionID == "" {
		return ""
	}
	openPlayURL := html.EscapeString(fmt.Sprintf("%s/open-play/%s", base, d.SessionID))
	adminURL := html.EscapeString(fmt.Sprintf("%s/mabar/%s", base, d.SessionID))
	return fmt.Sprintf(`🔗 <a href="%s">Halaman Open Play</a> · <a href="%s">Panel Admin</a>`, openPlayURL, adminURL)
}

func joinLines(parts ...string) string {
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if strings.TrimSpace(p) != "" {
			out = append(out, p)
		}
	}
	return strings.Join(out, "\n")
}

func formatTelegramJoinMessage(d openPlayNotificationData, isMember bool, assignedStatus string) string {
	title := "🏸 <b>Open Play — Pemain Bergabung</b>"
	statusLabel := "Terdaftar (Hadir)"
	if assignedStatus == "WAITING" {
		title = "⏳ <b>Open Play — Masuk Waiting List</b>"
		statusLabel = "Waiting List"
	}

	return joinLines(
		title,
		formatSessionHeaderLines(d),
		fmt.Sprintf("👤 Pemain: <b>%s</b> (%s)", html.EscapeString(d.PlayerName), participantTypeLabel(isMember)),
		fmt.Sprintf("🏷 Status: <b>%s</b>", statusLabel),
		formatQuotaSummaryLines(d.Quotas),
		formatSessionLinksLine(d),
	)
}

func formatTelegramAbsentMessage(d openPlayNotificationData) string {
	return joinLines(
		"🚫 <b>Open Play — Member Tidak Hadir</b>",
		formatSessionHeaderLines(d),
		fmt.Sprintf("👤 Member: <b>%s</b>", html.EscapeString(d.PlayerName)),
		"🔄 1 slot Member otomatis ditransfer ke Non-Member.",
		formatQuotaSummaryLines(d.Quotas),
		formatSessionLinksLine(d),
	)
}

func formatTelegramCancelWaitingMessage(d openPlayNotificationData, isMember bool, reason string) string {
	return joinLines(
		"↩️ <b>Open Play — Batal Waiting List</b>",
		formatSessionHeaderLines(d),
		fmt.Sprintf("👤 Pemain: <b>%s</b> (%s)", html.EscapeString(d.PlayerName), participantTypeLabel(isMember)),
		fmt.Sprintf("📝 Alasan: %s", html.EscapeString(reason)),
		formatQuotaSummaryLines(d.Quotas),
		formatSessionLinksLine(d),
	)
}

func formatTelegramCancelPendingMessage(d openPlayNotificationData, isMember bool, reason string) string {
	return joinLines(
		"⚠️ <b>Open Play — Pengajuan Pembatalan (Perlu Review)</b>",
		formatSessionHeaderLines(d),
		fmt.Sprintf("👤 Pemain: <b>%s</b> (%s)", html.EscapeString(d.PlayerName), participantTypeLabel(isMember)),
		fmt.Sprintf("📝 Alasan: %s", html.EscapeString(reason)),
		formatQuotaSummaryLines(d.Quotas),
		formatSessionLinksLine(d),
	)
}

func formatTelegramCancelApprovedMessage(d openPlayNotificationData, isMember bool, promotedPlayer *string) string {
	detail := "🏷 Status akhir: <b>Cancelled</b>"
	if isMember {
		detail = "🔄 Status akhir: <b>Absent</b> (1 slot Member ditransfer ke Non-Member)"
	}
	promotedLine := ""
	if promotedPlayer != nil && strings.TrimSpace(*promotedPlayer) != "" {
		promotedLine = fmt.Sprintf("🔼 Auto-fill dari Waiting List: <b>%s</b>", html.EscapeString(*promotedPlayer))
	}

	return joinLines(
		"✅ <b>Open Play — Pembatalan Disetujui</b>",
		formatSessionHeaderLines(d),
		fmt.Sprintf("👤 Pemain: <b>%s</b> (%s)", html.EscapeString(d.PlayerName), participantTypeLabel(isMember)),
		detail,
		promotedLine,
		formatQuotaSummaryLines(d.Quotas),
		formatSessionLinksLine(d),
	)
}

func formatTelegramCancelRejectedMessage(d openPlayNotificationData, isMember bool, adminNotes string) string {
	notesLine := ""
	if strings.TrimSpace(adminNotes) != "" {
		notesLine = fmt.Sprintf("💬 Catatan Admin: %s", html.EscapeString(adminNotes))
	}

	return joinLines(
		"❌ <b>Open Play — Pembatalan Ditolak</b>",
		formatSessionHeaderLines(d),
		fmt.Sprintf("👤 Pemain: <b>%s</b> (%s)", html.EscapeString(d.PlayerName), participantTypeLabel(isMember)),
		notesLine,
		formatQuotaSummaryLines(d.Quotas),
		formatSessionLinksLine(d),
	)
}

// autoFillFromWaitingList promotes waiting list players to active slots when slots become available
func (s *Service) autoFillFromWaitingList(ctx context.Context, sessionID string) {
	for {
		// Get current session data
		var maxMembers, maxNonMembers, maxWaitingList int
		var opensAt, memberClosesAt, closesAt *time.Time
		err := s.db.QueryRow(ctx, `
			SELECT max_members, max_non_members, max_waiting_list, 
			       registration_opens_at, member_registration_closes_at, registration_closes_at
			FROM mabar_sessions
			WHERE id = $1`, sessionID).Scan(&maxMembers, &maxNonMembers, &maxWaitingList, &opensAt, &memberClosesAt, &closesAt)
		if err != nil {
			return
		}

		// Count current registrations
		var memberCount, nonMemberCount, waitingCount int
		_ = s.db.QueryRow(ctx, `SELECT COUNT(*) FROM attendances WHERE session_id = $1 AND status IN ('LISTED', 'CONFIRMED', 'PRESENT') AND is_member = true`, sessionID).Scan(&memberCount)
		_ = s.db.QueryRow(ctx, `SELECT COUNT(*) FROM attendances WHERE session_id = $1 AND status IN ('LISTED', 'CONFIRMED', 'PRESENT') AND is_member = false`, sessionID).Scan(&nonMemberCount)
		_ = s.db.QueryRow(ctx, `SELECT COUNT(*) FROM attendances WHERE session_id = $1 AND status = 'WAITING'`, sessionID).Scan(&waitingCount)

		if waitingCount == 0 {
			return // No one in waiting list
		}

		// Calculate registration status and quotas
		now := time.Now().UTC()
		status := computeRegistrationStatus(opensAt, memberClosesAt, closesAt, now)
		quotas := computeRegistrationQuotas(maxMembers, maxNonMembers, maxWaitingList, memberCount, nonMemberCount, waitingCount, status, memberClosesAt, now)

		// Check if there are available slots (member or non-member)
		if quotas.AvailableMemberSlots <= 0 && quotas.AvailableNonMemberSlots <= 0 {
			return // No available slots
		}

		// Find earliest waiting player
		tx, err := s.db.Begin(ctx)
		if err != nil {
			return
		}
		defer tx.Rollback(ctx)

		var attID, playerID, playerName string
		var isMember bool
		err = tx.QueryRow(ctx, `
			SELECT a.id::text, a.player_id::text, p.name, a.is_member
			FROM attendances a
			JOIN players p ON a.player_id = p.id
			WHERE a.session_id = $1 AND a.status = 'WAITING'
			ORDER BY a.listed_at ASC
			LIMIT 1
			FOR UPDATE OF a`, sessionID).Scan(&attID, &playerID, &playerName, &isMember)

		if err != nil {
			return // No waiting players found
		}

		// Determine target status based on available slots and member status
		targetStatus := "PRESENT"
		targetIsMember := isMember
		if isMember && quotas.AvailableMemberSlots > 0 {
			// Member has member slot available
			targetStatus = "PRESENT"
		} else if !isMember && quotas.AvailableNonMemberSlots > 0 {
			// Non-member has non-member slot available
			targetStatus = "PRESENT"
		} else if isMember && quotas.AvailableNonMemberSlots > 0 {
			// Member can take non-member slot if member slots are full
			targetStatus = "PRESENT"
			targetIsMember = false // Convert to non-member
		} else {
			return // No suitable slot
		}

		// Promote player from waiting to active
		_, err = tx.Exec(ctx, `
			UPDATE attendances
			SET status = $1, is_member = $2, listed_at = now()
			WHERE id = $3`, targetStatus, targetIsMember, attID)

		if err != nil {
			return
		}

		if err := tx.Commit(ctx); err != nil {
			return
		}

		// Send notification
		s.notifyOpenPlayAsync(sessionID, playerID, func(d openPlayNotificationData) string {
			return joinLines(
				"🎉 <b>Open Play — Auto-Promote dari Waiting List</b>",
				formatSessionHeaderLines(d),
				fmt.Sprintf("👤 Pemain: <b>%s</b> (%s)", html.EscapeString(d.PlayerName), participantTypeLabel(targetIsMember)),
				"✅ Status: <b>Terdaftar Aktif</b> (slot tersedia setelah update kuota)",
				formatQuotaSummaryLines(d.Quotas),
				formatSessionLinksLine(d),
			)
		})

		// Continue loop to check if more players can be promoted
	}
}
