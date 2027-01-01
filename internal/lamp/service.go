package lamp

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/text/unicode/norm"

	"github.com/parszykm/faro/internal/db"
)

const (
	// MinNameRunes and MaxNameRunes bound a lamp's table name in Unicode code points.
	MinNameRunes = 1
	MaxNameRunes = 40

	// MaxDescriptionRunes bounds an optional lamp description in Unicode code points.
	MaxDescriptionRunes = 200

	zeroWidthJoiner        = '\u200d'
	emojiVariationSelector = '\ufe0f'

	sqlstateUniqueViolation = "23505"
	nameUniqueConstraint    = "lamps_venue_id_name_key"
)

// Domain sentinel errors.
var (
	ErrInvalidName        = errors.New("lamp: table name must be 1 to 40 characters without control characters")
	ErrInvalidDescription = errors.New("lamp: description must be at most 200 characters without control characters")
	ErrUnknownCode        = errors.New("lamp: unknown pairing code")
	ErrPairedElsewhere    = errors.New("lamp: already paired to another venue")
	ErrNameTaken          = errors.New("lamp: table name is already taken")
)

// AlreadyPairedError indicates the lamp is already paired to the caller's own
// venue and carries its existing table name without modifying it.
type AlreadyPairedError struct {
	LampID      uuid.UUID
	CurrentName string
}

func (e *AlreadyPairedError) Error() string {
	return "lamp: already paired to this venue"
}

// Lamp represents a lamp paired to a single venue.
type Lamp struct {
	ID          uuid.UUID
	VenueID     db.VenueID
	PairingCode string // canonical 8-character Crockford base32 code
	Name        string
	Description string // empty when absent
	PairedAt    time.Time
	// ActiveCallAt is when the lamp's waiting call was made, or nil when idle.
	ActiveCallAt *time.Time
}

// selectLamps reads the current venue's lamps in the column order expected by
// scanLampRow. A lamp has at most one call that is not dismissed.
const selectLamps = `
	SELECT l.id, l.pairing_code, l.venue_id::text, l.name, l.description, l.paired_at, c.called_at
	  FROM public.lamps AS l
	  LEFT JOIN public.active_calls AS c ON c.lamp_id = l.id AND c.dismissed_at IS NULL`

// Service performs tenant-scoped lamp pairing and listing strictly inside
// (*db.DB).WithVenue.
type Service struct {
	db *db.DB
}

// NewService constructs a lamp Service.
func NewService(database *db.DB) *Service {
	return &Service{db: database}
}

// NormalizeName cleans raw with normalizeText and enforces the 1..40 Unicode
// code point limit. A name with nothing visible in it is rejected.
func NormalizeName(raw string) (string, error) {
	s, ok := normalizeText(raw)
	if !ok {
		return "", ErrInvalidName
	}
	n := utf8.RuneCountInString(s)
	if n < MinNameRunes || n > MaxNameRunes {
		return "", ErrInvalidName
	}
	return s, nil
}

// NormalizeDescription cleans raw with normalizeText and enforces the 200 code
// point limit. Input with nothing visible in it returns ("", nil).
func NormalizeDescription(raw string) (string, error) {
	s, ok := normalizeText(raw)
	if !ok || utf8.RuneCountInString(s) > MaxDescriptionRunes {
		return "", ErrInvalidDescription
	}
	return s, nil
}

// normalizeText rejects control characters (including tabs and newlines, before
// whitespace is collapsed), removes invisible format characters, NFC-normalizes,
// and trims and collapses whitespace. Two texts that look the same must compare
// equal, or the bar could show two identical tables.
func normalizeText(raw string) (string, bool) {
	if strings.ContainsFunc(raw, unicode.IsControl) {
		return "", false
	}
	s := norm.NFC.String(stripInvisible(raw))
	return strings.Join(strings.Fields(s), " "), true
}

// stripInvisible removes Unicode format characters (zero-width spaces, bidi
// marks, soft hyphens). It keeps a zero-width joiner only inside an emoji
// sequence, where it changes what is displayed.
func stripInvisible(raw string) string {
	runes := []rune(raw)
	out := make([]rune, 0, len(runes))
	for i, r := range runes {
		if unicode.Is(unicode.Cf, r) {
			insideEmoji := r == zeroWidthJoiner &&
				len(out) > 0 && isEmojiPart(out[len(out)-1]) &&
				i+1 < len(runes) && unicode.Is(unicode.So, runes[i+1])
			if !insideEmoji {
				continue
			}
		}
		out = append(out, r)
	}
	return string(out)
}

// isEmojiPart reports whether r can precede a joiner in an emoji sequence: a
// symbol, a skin tone modifier, or the emoji variation selector.
func isEmojiPart(r rune) bool {
	return unicode.In(r, unicode.So, unicode.Sk) || r == emojiVariationSelector
}

// Pair assigns an unpaired lamp identified by rawCode to venueID inside a
// single WithVenue transaction and returns the paired lamp.
func (s *Service) Pair(ctx context.Context, venueID db.VenueID, rawCode, rawName, rawDescription string) (Lamp, error) {
	code, err := NormalizePairingCode(rawCode)
	if err != nil {
		return Lamp{}, err
	}
	name, err := NormalizeName(rawName)
	if err != nil {
		return Lamp{}, err
	}
	description, err := NormalizeDescription(rawDescription)
	if err != nil {
		return Lamp{}, err
	}

	var descArg *string
	if description != "" {
		descArg = &description
	}

	var paired Lamp
	err = s.db.WithVenue(ctx, venueID, func(tx pgx.Tx) error {
		var (
			outcome     string
			lampID      *uuid.UUID
			currentName *string
		)
		if err := tx.QueryRow(ctx,
			"SELECT outcome, lamp_id, current_name FROM app_sys.pair_lamp($1, $2, $3)",
			code, name, descArg,
		).Scan(&outcome, &lampID, &currentName); err != nil {
			return err
		}

		switch outcome {
		case "unknown_code":
			return ErrUnknownCode
		case "paired_elsewhere":
			return ErrPairedElsewhere
		case "already_paired":
			if lampID == nil || currentName == nil {
				return errors.New("lamp: pair_lamp returned incomplete already_paired outcome")
			}
			return &AlreadyPairedError{
				LampID:      *lampID,
				CurrentName: *currentName,
			}
		case "paired":
			if lampID == nil {
				return errors.New("lamp: pair_lamp returned nil lamp_id")
			}
			return scanLampRow(tx.QueryRow(ctx, selectLamps+" WHERE l.id = $1", *lampID), &paired)
		default:
			return fmt.Errorf("lamp: unexpected pair_lamp outcome %q", outcome)
		}
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == sqlstateUniqueViolation && pgErr.ConstraintName == nameUniqueConstraint {
			return Lamp{}, ErrNameTaken
		}
		var alreadyErr *AlreadyPairedError
		if errors.Is(err, ErrUnknownCode) || errors.Is(err, ErrPairedElsewhere) || errors.As(err, &alreadyErr) {
			return Lamp{}, err
		}
		return Lamp{}, fmt.Errorf("lamp: pair: %w", err)
	}

	return paired, nil
}

// List returns all lamps paired to venueID ordered by name, id, or an empty
// slice when the venue has no paired lamps.
func (s *Service) List(ctx context.Context, venueID db.VenueID) ([]Lamp, error) {
	lamps := make([]Lamp, 0)
	err := s.db.WithVenue(ctx, venueID, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, selectLamps+" ORDER BY l.name, l.id")
		if err != nil {
			return err
		}
		defer rows.Close()

		for rows.Next() {
			var l Lamp
			if err := scanLampRow(rows, &l); err != nil {
				return err
			}
			lamps = append(lamps, l)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("lamp: list: %w", err)
	}
	return lamps, nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanLampRow(row rowScanner, dst *Lamp) error {
	var (
		venueStr string
		desc     *string
	)
	if err := row.Scan(&dst.ID, &dst.PairingCode, &venueStr, &dst.Name, &desc, &dst.PairedAt, &dst.ActiveCallAt); err != nil {
		return err
	}
	vID, err := db.ParseVenueID(venueStr)
	if err != nil {
		return fmt.Errorf("lamp: parse venue id: %w", err)
	}
	dst.VenueID = vID
	if desc != nil {
		dst.Description = *desc
	} else {
		dst.Description = ""
	}
	return nil
}
