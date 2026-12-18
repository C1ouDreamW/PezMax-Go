package kadmin

import (
	"bytes"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"io"
	"math"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/gin-gonic/gin"
)

const (
	defaultCaptchaTTL                       = 2 * time.Minute
	defaultLoginFailureThreshold            = 5
	defaultLoginIPFailureThreshold          = 20
	defaultSensitiveRateWindow              = time.Minute
	defaultCaptchaImageRateLimit            = 60
	defaultSecurityQuestionIPRateLimit      = 20
	defaultSecurityQuestionAccountRateLimit = 5
	defaultResetPasswordIPRateLimit         = 20
	defaultResetPasswordAccountRateLimit    = 10
	defaultSecurityAnswerFailureThreshold   = 5
	defaultSecurityAnswerFailureWindow      = 15 * time.Minute
	defaultSecurityAnswerLockDuration       = 15 * time.Minute
	idempotencyProcessingTTL                = 30 * time.Second
	idempotencyBodyLimit                    = 32 << 20
	idempotencyResponseLimit                = 1 << 20
)

var (
	errCaptchaInvalid      = errors.New("invalid captcha")
	errIdempotencyConflict = errors.New("idempotency key conflicts with another request")
	errIdempotencyRunning  = errors.New("request with this idempotency key is still running")
)

type securityPolicy struct {
	CaptchaEnabled                   bool
	CaptchaTTL                       time.Duration
	LoginLockEnabled                 bool
	LoginFailureThreshold            int
	LoginIPFailureThreshold          int
	LoginFailureWindow               time.Duration
	LoginLockDuration                time.Duration
	LoginIPWhitelist                 []string
	IdempotencyTTL                   time.Duration
	SensitiveRateWindow              time.Duration
	CaptchaImageRateLimit            int
	SecurityQuestionIPRateLimit      int
	SecurityQuestionAccountRateLimit int
	ResetPasswordIPRateLimit         int
	ResetPasswordAccountRateLimit    int
	SecurityAnswerFailureThreshold   int
	SecurityAnswerFailureWindow      time.Duration
	SecurityAnswerLockDuration       time.Duration
}

type captchaChallenge struct {
	ID        string `json:"id"`
	Image     string `json:"image"`
	ExpiresIn int    `json:"expiresIn"`
}

type idempotencyStoredResponse struct {
	Body        string `json:"body,omitempty"`
	ContentType string `json:"contentType,omitempty"`
	Digest      string `json:"digest"`
	Owner       string `json:"owner"`
	State       string `json:"state"`
	Status      int    `json:"status,omitempty"`
}

type idempotencyReservation struct {
	key        string
	processing string
	digest     string
}

type idempotencyBeginResult struct {
	reservation *idempotencyReservation
	replay      *idempotencyStoredResponse
}

type redisDoer interface {
	do(...string) (interface{}, error)
}

type securityService struct {
	keyPrefix string
	redis     redisDoer
	secret    []byte
}

func newSecurityService(auth *authService) *securityService {
	return &securityService{
		keyPrefix: auth.keyPrefix + ":security",
		redis:     auth.redis,
		secret:    auth.secret,
	}
}

func (s *Store) loadSecurityPolicy() securityPolicy {
	values, err := s.readSystemConfig()
	if err != nil {
		values = defaultSystemConfigValues()
	}
	return securityPolicy{
		CaptchaEnabled:                   configBool(values, "security.captcha_enabled", false),
		CaptchaTTL:                       time.Duration(configInt(values, "security.captcha_ttl_seconds", 120, 30, 600)) * time.Second,
		LoginLockEnabled:                 configBool(values, "security.login_lock_enabled", true),
		LoginFailureThreshold:            configInt(values, "security.login_failure_threshold", defaultLoginFailureThreshold, 2, 20),
		LoginIPFailureThreshold:          configInt(values, "security.login_ip_failure_threshold", defaultLoginIPFailureThreshold, 5, 100),
		LoginFailureWindow:               time.Duration(configInt(values, "security.login_failure_window_minutes", 15, 1, 1440)) * time.Minute,
		LoginLockDuration:                time.Duration(configInt(values, "security.login_lock_minutes", 15, 1, 1440)) * time.Minute,
		LoginIPWhitelist:                 splitConfigList(values["security.login_ip_whitelist"]),
		IdempotencyTTL:                   time.Duration(configInt(values, "security.idempotency_ttl_seconds", 300, 30, 86400)) * time.Second,
		SensitiveRateWindow:              time.Duration(configInt(values, "security.sensitive_rate_window_seconds", int(defaultSensitiveRateWindow.Seconds()), 10, 3600)) * time.Second,
		CaptchaImageRateLimit:            configInt(values, "security.captcha_image_rate_limit", defaultCaptchaImageRateLimit, 5, 600),
		SecurityQuestionIPRateLimit:      configInt(values, "security.security_question_ip_rate_limit", defaultSecurityQuestionIPRateLimit, 2, 200),
		SecurityQuestionAccountRateLimit: configInt(values, "security.security_question_account_rate_limit", defaultSecurityQuestionAccountRateLimit, 1, 100),
		ResetPasswordIPRateLimit:         configInt(values, "security.reset_password_ip_rate_limit", defaultResetPasswordIPRateLimit, 2, 200),
		ResetPasswordAccountRateLimit:    configInt(values, "security.reset_password_account_rate_limit", defaultResetPasswordAccountRateLimit, 1, 100),
		SecurityAnswerFailureThreshold:   configInt(values, "security.security_answer_failure_threshold", defaultSecurityAnswerFailureThreshold, 2, 20),
		SecurityAnswerFailureWindow:      time.Duration(configInt(values, "security.security_answer_failure_window_minutes", int(defaultSecurityAnswerFailureWindow.Minutes()), 1, 1440)) * time.Minute,
		SecurityAnswerLockDuration:       time.Duration(configInt(values, "security.security_answer_lock_minutes", int(defaultSecurityAnswerLockDuration.Minutes()), 1, 1440)) * time.Minute,
	}
}

func configBool(values map[string]string, key string, fallback bool) bool {
	value, ok := values[key]
	if !ok {
		return fallback
	}
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}

func configInt(values map[string]string, key string, fallback, minimum, maximum int) int {
	value, err := strconv.Atoi(strings.TrimSpace(values[key]))
	if err != nil || value < minimum || value > maximum {
		return fallback
	}
	return value
}

func splitConfigList(value string) []string {
	fields := strings.FieldsFunc(value, func(r rune) bool { return r == ',' || r == ';' || unicode.IsSpace(r) })
	result := make([]string, 0, len(fields))
	for _, field := range fields {
		if item := strings.TrimSpace(field); item != "" {
			result = append(result, item)
		}
	}
	return result
}

func (s *securityService) issueCaptcha(ttl time.Duration) (captchaChallenge, error) {
	return s.issueCaptchaRendered(captchaPNG, ttl)
}

// issueCaptchaRendered issues a one-time challenge whose image is produced by
// the given renderer, so callers can pick the wire format: the admin console
// uses a PNG data URI while the desktop client expects a bare base64 JPEG.
func (s *securityService) issueCaptchaRendered(render func(string) (string, error), ttl time.Duration) (captchaChallenge, error) {
	if ttl <= 0 {
		ttl = defaultCaptchaTTL
	}
	answer, err := randomCaptchaCode(6)
	if err != nil {
		return captchaChallenge{}, err
	}
	imageData, err := render(answer)
	if err != nil {
		return captchaChallenge{}, err
	}
	id, err := randomHex(16)
	if err != nil {
		return captchaChallenge{}, err
	}
	if err := s.storeCaptcha(id, answer, ttl); err != nil {
		return captchaChallenge{}, err
	}
	return captchaChallenge{ID: id, Image: imageData, ExpiresIn: int(ttl.Seconds())}, nil
}

func (s *securityService) storeCaptcha(id, answer string, ttl time.Duration) error {
	digest := s.captchaDigest(id, answer)
	result, err := s.redis.do("SET", s.captchaKey(id), digest, "NX", "EX", durationSeconds(ttl))
	if err != nil {
		return err
	}
	if result != "OK" {
		return errors.New("captcha state was not stored")
	}
	return nil
}

func randomCaptchaCode(length int) (string, error) {
	// Broadened from digits-only to an unambiguous uppercase alphanumeric
	// alphabet; verifyCaptcha uppercases the submitted answer, matching the
	// digest normalization that was already in place.
	const alphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	if length <= 0 {
		return "", errors.New("captcha length must be positive")
	}
	code := make([]byte, length)
	for index := range code {
		value, err := secureRandomInt(len(alphabet))
		if err != nil {
			return "", err
		}
		code[index] = alphabet[value]
	}
	return string(code), nil
}

type captchaPoint struct{ x, y float64 }
type captchaPath []captchaPoint

func captchaCurve(coords ...float64) captchaPath {
	path := make(captchaPath, 0, len(coords)/2)
	for index := 0; index+1 < len(coords); index += 2 {
		path = append(path, captchaPoint{coords[index], coords[index+1]})
	}
	return path
}

// captchaGlyphs defines vector strokes in a normalized [0,1] box instead of
// the former fixed 5x7 bitmap cells. Every glyph is font-independent and
// rasterized through a randomized affine transform + thick brush, so no
// fixed pixel template survives to be decoded at fixed coordinates.
var captchaGlyphs = map[rune][]captchaPath{
	'0': {captchaCurve(0.15, 0.05, 0.85, 0.05, 0.95, 0.25, 0.95, 0.75, 0.85, 0.95, 0.15, 0.95, 0.05, 0.75, 0.05, 0.25, 0.15, 0.05)},
	'1': {captchaCurve(0.25, 0.25, 0.5, 0.05, 0.5, 0.95), captchaCurve(0.25, 0.95, 0.75, 0.95)},
	'2': {captchaCurve(0.1, 0.25, 0.25, 0.05, 0.75, 0.05, 0.9, 0.25, 0.85, 0.45, 0.1, 0.95, 0.9, 0.95)},
	'3': {captchaCurve(0.1, 0.1, 0.85, 0.05, 0.5, 0.45, 0.75, 0.6, 0.85, 0.8, 0.6, 0.95, 0.1, 0.9)},
	'4': {captchaCurve(0.75, 0.95, 0.75, 0.05, 0.05, 0.65, 0.95, 0.65)},
	'5': {captchaCurve(0.9, 0.05, 0.15, 0.05, 0.1, 0.45, 0.7, 0.45, 0.9, 0.65, 0.75, 0.95, 0.1, 0.9)},
	'6': {captchaCurve(0.8, 0.05, 0.25, 0.05, 0.05, 0.5, 0.05, 0.8, 0.25, 0.95, 0.75, 0.95, 0.9, 0.8, 0.85, 0.55, 0.25, 0.5)},
	'7': {captchaCurve(0.05, 0.05, 0.95, 0.05, 0.5, 0.95)},
	'8': {captchaCurve(0.15, 0.05, 0.85, 0.05, 0.9, 0.25, 0.75, 0.45, 0.25, 0.55, 0.1, 0.75, 0.15, 0.95, 0.85, 0.95, 0.9, 0.75, 0.75, 0.55, 0.25, 0.45, 0.1, 0.25, 0.15, 0.05)},
	'9': {captchaCurve(0.15, 0.95, 0.85, 0.95, 0.95, 0.5, 0.8, 0.05, 0.25, 0.05, 0.1, 0.25, 0.1, 0.55, 0.25, 0.65, 0.85, 0.5)},
	'A': {captchaCurve(0.05, 0.95, 0.5, 0.05, 0.95, 0.95), captchaCurve(0.22, 0.62, 0.78, 0.62)},
	'B': {captchaCurve(0.1, 0.05, 0.1, 0.95), captchaCurve(0.1, 0.08, 0.65, 0.05, 0.85, 0.2, 0.8, 0.4, 0.1, 0.48), captchaCurve(0.1, 0.48, 0.75, 0.48, 0.92, 0.65, 0.85, 0.88, 0.1, 0.92)},
	'C': {captchaCurve(0.9, 0.25, 0.7, 0.05, 0.3, 0.05, 0.1, 0.3, 0.1, 0.7, 0.3, 0.95, 0.7, 0.95, 0.9, 0.75)},
	'D': {captchaCurve(0.1, 0.05, 0.1, 0.95), captchaCurve(0.1, 0.05, 0.6, 0.05, 0.9, 0.3, 0.9, 0.7, 0.6, 0.95, 0.1, 0.95)},
	'E': {captchaCurve(0.9, 0.05, 0.1, 0.05, 0.1, 0.95, 0.9, 0.95), captchaCurve(0.1, 0.5, 0.75, 0.5)},
	'F': {captchaCurve(0.9, 0.05, 0.1, 0.05, 0.1, 0.95), captchaCurve(0.1, 0.5, 0.75, 0.5)},
	'G': {captchaCurve(0.9, 0.25, 0.7, 0.05, 0.3, 0.05, 0.1, 0.3, 0.1, 0.7, 0.3, 0.95, 0.7, 0.95, 0.9, 0.8, 0.9, 0.52, 0.55, 0.52)},
	'H': {captchaCurve(0.1, 0.05, 0.1, 0.95), captchaCurve(0.9, 0.05, 0.9, 0.95), captchaCurve(0.1, 0.5, 0.9, 0.5)},
	'I': {captchaCurve(0.5, 0.05, 0.5, 0.95), captchaCurve(0.25, 0.05, 0.75, 0.05), captchaCurve(0.25, 0.95, 0.75, 0.95)},
	'J': {captchaCurve(0.85, 0.05, 0.85, 0.75, 0.7, 0.95, 0.3, 0.95, 0.15, 0.8, 0.15, 0.65)},
	'K': {captchaCurve(0.1, 0.05, 0.1, 0.95), captchaCurve(0.9, 0.05, 0.1, 0.5, 0.9, 0.95)},
	'L': {captchaCurve(0.1, 0.05, 0.1, 0.95, 0.9, 0.95)},
	'M': {captchaCurve(0.05, 0.95, 0.05, 0.05, 0.5, 0.55, 0.95, 0.05, 0.95, 0.95)},
	'N': {captchaCurve(0.05, 0.95, 0.05, 0.05, 0.95, 0.95, 0.95, 0.05)},
	'O': {captchaCurve(0.1, 0.2, 0.3, 0.05, 0.7, 0.05, 0.9, 0.2, 0.9, 0.8, 0.7, 0.95, 0.3, 0.95, 0.1, 0.8, 0.1, 0.2)},
	'P': {captchaCurve(0.1, 0.95, 0.1, 0.05, 0.7, 0.05, 0.9, 0.2, 0.85, 0.45, 0.65, 0.58, 0.1, 0.58)},
	'Q': {captchaCurve(0.1, 0.2, 0.3, 0.05, 0.7, 0.05, 0.9, 0.2, 0.9, 0.8, 0.7, 0.95, 0.3, 0.95, 0.1, 0.8, 0.1, 0.2), captchaCurve(0.65, 0.65, 0.95, 0.95)},
	'R': {captchaCurve(0.1, 0.95, 0.1, 0.05, 0.7, 0.05, 0.9, 0.2, 0.85, 0.45, 0.65, 0.58, 0.1, 0.58), captchaCurve(0.5, 0.58, 0.9, 0.95)},
	'S': {captchaCurve(0.9, 0.2, 0.75, 0.05, 0.3, 0.05, 0.1, 0.2, 0.15, 0.4, 0.5, 0.5, 0.8, 0.58, 0.9, 0.78, 0.7, 0.95, 0.3, 0.95, 0.1, 0.8)},
	'T': {captchaCurve(0.05, 0.05, 0.95, 0.05), captchaCurve(0.5, 0.05, 0.5, 0.95)},
	'U': {captchaCurve(0.1, 0.05, 0.1, 0.75, 0.3, 0.95, 0.7, 0.95, 0.9, 0.75, 0.9, 0.05)},
	'V': {captchaCurve(0.05, 0.05, 0.5, 0.95, 0.95, 0.05)},
	'W': {captchaCurve(0.05, 0.05, 0.25, 0.95, 0.5, 0.45, 0.75, 0.95, 0.95, 0.05)},
	'X': {captchaCurve(0.05, 0.05, 0.95, 0.95), captchaCurve(0.95, 0.05, 0.05, 0.95)},
	'Y': {captchaCurve(0.05, 0.05, 0.5, 0.5, 0.95, 0.05), captchaCurve(0.5, 0.5, 0.5, 0.95)},
	'Z': {captchaCurve(0.05, 0.05, 0.95, 0.05, 0.05, 0.95, 0.95, 0.95)},
}

func captchaPNG(answer string) (string, error) {
	canvas, err := renderCaptcha(answer)
	if err != nil {
		return "", err
	}
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, canvas); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(encoded.Bytes()), nil
}

// captchaJPEG renders the same challenge as a bare base64 JPEG payload.
// The desktop client prepends its own "data:image/jpeg;base64," prefix, so no
// data URI scheme is embedded here.
func captchaJPEG(answer string) (string, error) {
	canvas, err := renderCaptcha(answer)
	if err != nil {
		return "", err
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, canvas, &jpeg.Options{Quality: 90}); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(encoded.Bytes()), nil
}

func renderCaptcha(answer string) (*image.RGBA, error) {
	const width, height = 190, 56
	if len([]rune(answer)) == 0 {
		return nil, errors.New("captcha answer must not be empty")
	}
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	draw.Draw(canvas, canvas.Bounds(), &image.Uniform{C: color.RGBA{R: 246, G: 248, B: 251, A: 255}}, image.Point{}, draw.Src)

	// Cryptographically sourced draws, with one sticky error deferred to the
	// end of the render to keep layout code readable.
	var rngErr error
	next := func(max int) int {
		if rngErr != nil {
			return 0
		}
		value, err := secureRandomInt(max)
		if err != nil {
			rngErr = err
			return 0
		}
		return value
	}

	for range 10 {
		x1, y1 := next(width), next(height)
		x2, y2 := next(width), next(height)
		shade := next(40)
		drawThickCaptchaLine(canvas, x1, y1, x2, y2, 1,
			color.RGBA{R: uint8(168 + shade), G: uint8(178 + shade), B: uint8(192 + shade), A: 255})
	}

	foreground := [...]color.RGBA{
		{R: 25, G: 62, B: 110, A: 255},
		{R: 92, G: 38, B: 116, A: 255},
		{R: 28, G: 91, B: 73, A: 255},
		{R: 118, G: 47, B: 30, A: 255},
		{R: 30, G: 58, B: 48, A: 255},
	}
	characters := []rune(strings.ToUpper(strings.TrimSpace(answer)))
	cursorX := 6 + next(10)
	for _, character := range characters {
		glyph, ok := captchaGlyphs[character]
		if !ok {
			return nil, errors.New("captcha contains an unsupported character")
		}
		charWidth := 14 + next(7)
		charHeight := 24 + next(9)
		gap := 2 + next(5)
		topY := 4 + next(8)
		centerX := float64(cursorX + charWidth/2)
		centerY := float64(topY + charHeight/2)
		angle := float64(next(701)-350) / 1000.0
		shear := float64(next(601)-300) / 1000.0
		cosine, sine := math.Cos(angle), math.Sin(angle)
		colorIndex := next(len(foreground))
		thickness := 2 + next(2)
		phase := float64(next(628)) / 100.0
		colorValue := foreground[colorIndex]

		for _, path := range glyph {
			previousX, previousY := 0.0, 0.0
			for index, point := range path {
				localX := (point.x - 0.5) * float64(charWidth)
				localY := (point.y - 0.5) * float64(charHeight)
				sx := localX + shear*localY
				x := centerX + cosine*sx - sine*localY + float64(next(5)-2)
				y := centerY + sine*sx + cosine*localY + float64(next(5)-2)
				// Mild wave warp defeats rectangular cell extraction even when
				// two renders happen to land on similar placements.
				y += 1.4 * math.Sin(x*0.14+phase)
				pixelX, pixelY := int(math.Round(x)), int(math.Round(y))
				if index > 0 {
					drawThickCaptchaLine(canvas, int(math.Round(previousX)), int(math.Round(previousY)), pixelX, pixelY, thickness, colorValue)
				}
				previousX, previousY = x, y
			}
		}
		cursorX += charWidth + gap
	}
	if rngErr != nil {
		return nil, rngErr
	}

	// Overlapping interference: a decoy glyph stroke plus two crossing waves
	// drawn over the text layer.
	const decoyAlphabet = "23456789ABCDEFGHJKLMNPQRSTUVWXYZ"
	decoyRunes := []rune(decoyAlphabet)
	decoy := decoyRunes[next(len(decoyRunes))]
	if glyph := captchaGlyphs[decoy]; len(glyph) > 0 {
		centerX := float64(20 + next(width-40))
		centerY := float64(10 + next(height-20))
		angle := float64(next(701)-350) / 1000.0
		shear := float64(next(601)-300) / 1000.0
		cosine, sine := math.Cos(angle), math.Sin(angle)
		decoyWidth, decoyHeight := 12+next(10), 20+next(14)
		decoyColor := color.RGBA{R: uint8(140 + next(40)), G: uint8(150 + next(40)), B: uint8(165 + next(40)), A: 255}
		for _, path := range glyph[:1] {
			prevX, prevY := 0, 0
			for index, point := range path {
				localX := (point.x - 0.5) * float64(decoyWidth)
				localY := (point.y - 0.5) * float64(decoyHeight)
				sx := localX + shear*localY
				x := centerX + cosine*sx - sine*localY
				y := centerY + sine*sx + cosine*localY
				pixelX, pixelY := int(math.Round(x)), int(math.Round(y))
				if index > 0 {
					drawThickCaptchaLine(canvas, prevX, prevY, pixelX, pixelY, 1, decoyColor)
				}
				prevX, prevY = pixelX, pixelY
			}
		}
	}
	for range 2 {
		baseY := 12 + next(height-24)
		amplitude := 4 + next(8)
		frequency := 0.06 + float64(next(8))/100.0
		phase := float64(next(628)) / 100.0
		thickness := 1 + next(2)
		colorValue := color.RGBA{R: uint8(95 + next(45)), G: uint8(105 + next(45)), B: uint8(125 + next(45)), A: 255}
		prevX, prevY := 0, 0
		for x := 0; x < width; x += 3 {
			y := baseY + int(math.Round(float64(amplitude)*math.Sin(float64(x)*frequency+phase)))
			if x > 0 {
				drawThickCaptchaLine(canvas, prevX, prevY, x, y, thickness, colorValue)
			}
			prevX, prevY = x, y
		}
	}

	for range 190 {
		x, y := next(width), next(height)
		shade := next(90)
		canvas.SetRGBA(x, y, color.RGBA{R: uint8(85 + shade), G: uint8(95 + shade), B: uint8(110 + shade), A: 255})
	}
	if rngErr != nil {
		return nil, rngErr
	}
	return canvas, nil
}

func drawThickCaptchaLine(canvas *image.RGBA, x1, y1, x2, y2, thickness int, lineColor color.RGBA) {
	if thickness < 1 {
		thickness = 1
	}
	radius := thickness / 2
	dx := absInt(x2 - x1)
	sx := -1
	if x1 < x2 {
		sx = 1
	}
	dy := -absInt(y2 - y1)
	sy := -1
	if y1 < y2 {
		sy = 1
	}
	err := dx + dy
	for {
		for offsetX := 0; offsetX < thickness; offsetX++ {
			for offsetY := 0; offsetY < thickness; offsetY++ {
				pixelX, pixelY := x1+offsetX-radius, y1+offsetY-radius
				if image.Pt(pixelX, pixelY).In(canvas.Bounds()) {
					canvas.SetRGBA(pixelX, pixelY, lineColor)
				}
			}
		}
		if x1 == x2 && y1 == y2 {
			return
		}
		doubled := 2 * err
		if doubled >= dy {
			err += dy
			x1 += sx
		}
		if doubled <= dx {
			err += dx
			y1 += sy
		}
	}
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

func (s *securityService) verifyCaptcha(id, answer string) error {
	id = strings.TrimSpace(id)
	answer = strings.ToUpper(strings.TrimSpace(answer))
	if id == "" || answer == "" {
		return errCaptchaInvalid
	}
	stored, err := s.redis.do("GETDEL", s.captchaKey(id))
	if errors.Is(err, errRedisNil) {
		return errCaptchaInvalid
	}
	if err != nil {
		return err
	}
	value, ok := stored.(string)
	if !ok || subtle.ConstantTimeCompare([]byte(value), []byte(s.captchaDigest(id, answer))) != 1 {
		return errCaptchaInvalid
	}
	return nil
}

func (s *securityService) captchaDigest(id, answer string) string {
	return base64.RawURLEncoding.EncodeToString(signHS256([]byte(id+":"+strings.ToUpper(strings.TrimSpace(answer))), s.secret))
}

func (s *securityService) captchaKey(id string) string {
	return s.keyPrefix + ":captcha:" + tokenHash(id)
}

func secureRandomInt(max int) (int, error) {
	if max <= 0 {
		return 0, errors.New("random maximum must be positive")
	}
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return 0, err
	}
	return int(binary.BigEndian.Uint64(raw[:]) % uint64(max)), nil
}

func (s *securityService) loginLocked(account, ip string, policy securityPolicy) (bool, error) {
	if !policy.LoginLockEnabled {
		return false, nil
	}
	accountLocked, err := s.redisExists(s.loginLockKey("account", normalizeAccount(account)))
	if err != nil || accountLocked {
		return accountLocked, err
	}
	if ipWhitelisted(ip, policy.LoginIPWhitelist) {
		return false, nil
	}
	return s.redisExists(s.loginLockKey("ip", strings.TrimSpace(ip)))
}

func (s *securityService) recordLoginFailure(account, ip string, policy securityPolicy) (bool, error) {
	if !policy.LoginLockEnabled {
		return false, nil
	}
	locked, err := s.incrementLoginFailure("account", normalizeAccount(account), policy.LoginFailureThreshold, policy)
	if err != nil {
		return false, err
	}
	if !ipWhitelisted(ip, policy.LoginIPWhitelist) {
		ipLocked, ipErr := s.incrementLoginFailure("ip", strings.TrimSpace(ip), policy.LoginIPFailureThreshold, policy)
		if ipErr != nil {
			return false, ipErr
		}
		locked = locked || ipLocked
	}
	return locked, nil
}

func (s *securityService) incrementLoginFailure(kind, value string, threshold int, policy securityPolicy) (bool, error) {
	return s.incrementFailure(
		s.loginFailureKey(kind, value), s.loginLockKey(kind, value),
		threshold, policy.LoginFailureWindow, policy.LoginLockDuration,
	)
}

func (s *securityService) incrementFailure(failureKey, lockKey string, threshold int, window, lockDuration time.Duration) (bool, error) {
	script := `local count = redis.call('INCR', KEYS[1])
if count == 1 then redis.call('EXPIRE', KEYS[1], ARGV[1]) end
if count >= tonumber(ARGV[2]) then
  redis.call('SET', KEYS[2], '1', 'EX', ARGV[3])
  redis.call('DEL', KEYS[1])
  return 1
end
return 0`
	result, err := s.redis.do(
		"EVAL", script, "2",
		failureKey, lockKey,
		durationSeconds(window), strconv.Itoa(threshold), durationSeconds(lockDuration),
	)
	if err != nil {
		return false, err
	}
	locked, ok := result.(int64)
	return ok && locked == 1, nil
}

const rateLimitScript = `-- rate-limit
local count = redis.call('INCR', KEYS[1])
if count == 1 then redis.call('EXPIRE', KEYS[1], ARGV[1]) end
return count`

func (s *securityService) rateLimitKey(kind, value string) string {
	return fmt.Sprintf("%s:rate-limit:%s:%s", s.keyPrefix, kind, tokenHash(value))
}

// allowRateLimit enforces a sliding-window Redis counter with an explicit TTL.
// The returned duration is the remaining window when the request is rejected,
// so HTTP callers can surface Retry-After without guessing.
func (s *securityService) allowRateLimit(kind, value string, limit int, window time.Duration) (bool, time.Duration, error) {
	if limit <= 0 {
		return true, 0, nil
	}
	if window <= 0 {
		window = defaultSensitiveRateWindow
	}
	key := s.rateLimitKey(kind, value)
	result, err := s.redis.do("EVAL", rateLimitScript, "1", key, durationSeconds(window))
	if err != nil {
		return false, 0, err
	}
	count, ok := result.(int64)
	if !ok {
		return false, 0, fmt.Errorf("unexpected redis rate limit reply: %T", result)
	}
	if count <= int64(limit) {
		return true, 0, nil
	}
	ttlSeconds, ttlErr := s.redis.do("TTL", key)
	if ttlErr == nil {
		if parsed, ok := ttlSeconds.(int64); ok && parsed > 0 {
			return false, time.Duration(parsed) * time.Second, nil
		}
	}
	return false, window, nil
}

func (s *securityService) securityAnswerFailureKey(kind, value string) string {
	return fmt.Sprintf("%s:security-answer-failure:%s:%s", s.keyPrefix, kind, tokenHash(value))
}

func (s *securityService) securityAnswerLockKey(kind, value string) string {
	return fmt.Sprintf("%s:security-answer-lock:%s:%s", s.keyPrefix, kind, tokenHash(value))
}

func (s *securityService) securityAnswerLocked(account, ip string, policy securityPolicy) (bool, error) {
	accountLocked, err := s.redisExists(s.securityAnswerLockKey("account", normalizeAccount(account)))
	if err != nil || accountLocked {
		return accountLocked, err
	}
	if ipWhitelisted(ip, policy.LoginIPWhitelist) {
		return false, nil
	}
	return s.redisExists(s.securityAnswerLockKey("ip", strings.TrimSpace(ip)))
}

func (s *securityService) recordSecurityAnswerFailure(account, ip string, policy securityPolicy) (bool, error) {
	locked, err := s.incrementFailure(
		s.securityAnswerFailureKey("account", normalizeAccount(account)),
		s.securityAnswerLockKey("account", normalizeAccount(account)),
		policy.SecurityAnswerFailureThreshold,
		policy.SecurityAnswerFailureWindow,
		policy.SecurityAnswerLockDuration,
	)
	if err != nil {
		return false, err
	}
	if !ipWhitelisted(ip, policy.LoginIPWhitelist) {
		ipLocked, ipErr := s.incrementFailure(
			s.securityAnswerFailureKey("ip", strings.TrimSpace(ip)),
			s.securityAnswerLockKey("ip", strings.TrimSpace(ip)),
			policy.SecurityAnswerFailureThreshold,
			policy.SecurityAnswerFailureWindow,
			policy.SecurityAnswerLockDuration,
		)
		if ipErr != nil {
			return false, ipErr
		}
		locked = locked || ipLocked
	}
	return locked, nil
}

func (s *securityService) clearSecurityAnswerFailures(account, ip string) error {
	keys := []string{s.securityAnswerFailureKey("account", normalizeAccount(account))}
	if strings.TrimSpace(ip) != "" {
		keys = append(keys, s.securityAnswerFailureKey("ip", strings.TrimSpace(ip)))
	}
	args := append([]string{"DEL"}, keys...)
	_, err := s.redis.do(args...)
	return err
}

func (s *Store) allowDatumRateLimit(c *gin.Context, kind, subject string, limit int, window time.Duration) bool {
	allowed, retryAfter, err := s.security.allowRateLimit(kind, subject, limit, window)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "安全服务暂不可用，请稍后重试")
		return false
	}
	if !allowed {
		if retryAfter < time.Second {
			retryAfter = time.Second
		}
		c.Header("Retry-After", durationSeconds(retryAfter))
		fail(c, http.StatusTooManyRequests, "请求过于频繁，请稍后再试")
		return false
	}
	return true
}

func (s *Store) rejectDatumSecurityAnswerLock(c *gin.Context, account, ip string, policy securityPolicy) bool {
	locked, err := s.security.securityAnswerLocked(account, ip, policy)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "安全服务暂不可用，请稍后重试")
		return true
	}
	if !locked {
		return false
	}
	c.Header("Retry-After", durationSeconds(policy.SecurityAnswerLockDuration))
	fail(c, http.StatusTooManyRequests, "密保验证失败次数过多，请稍后再试")
	return true
}

func (s *Store) recordDatumSecurityAnswerFailure(c *gin.Context, account, ip string, policy securityPolicy) bool {
	lockedNow, err := s.security.recordSecurityAnswerFailure(account, ip, policy)
	if err != nil {
		fail(c, http.StatusServiceUnavailable, "安全服务暂不可用，请稍后重试")
		return true
	}
	if lockedNow {
		c.Header("Retry-After", durationSeconds(policy.SecurityAnswerLockDuration))
		fail(c, http.StatusTooManyRequests, "密保验证失败次数过多，请稍后再试")
		return true
	}
	return false
}

func (s *securityService) clearLoginFailures(account, ip string) error {
	keys := []string{s.loginFailureKey("account", normalizeAccount(account))}
	if strings.TrimSpace(ip) != "" {
		keys = append(keys, s.loginFailureKey("ip", strings.TrimSpace(ip)))
	}
	args := append([]string{"DEL"}, keys...)
	_, err := s.redis.do(args...)
	return err
}

func (s *securityService) unlockLogin(account, ip string) error {
	keys := []string{
		s.loginFailureKey("account", normalizeAccount(account)),
		s.loginLockKey("account", normalizeAccount(account)),
	}
	if strings.TrimSpace(ip) != "" {
		keys = append(keys, s.loginFailureKey("ip", strings.TrimSpace(ip)), s.loginLockKey("ip", strings.TrimSpace(ip)))
	}
	args := append([]string{"DEL"}, keys...)
	_, err := s.redis.do(args...)
	return err
}

func (s *securityService) redisExists(key string) (bool, error) {
	result, err := s.redis.do("EXISTS", key)
	if err != nil {
		return false, err
	}
	value, ok := result.(int64)
	if !ok {
		return false, fmt.Errorf("unexpected redis EXISTS reply: %T", result)
	}
	return value == 1, nil
}

func normalizeAccount(account string) string {
	return strings.ToLower(strings.TrimSpace(account))
}

func (s *securityService) loginFailureKey(kind, value string) string {
	return fmt.Sprintf("%s:login-failure:%s:%s", s.keyPrefix, kind, tokenHash(value))
}

func (s *securityService) loginLockKey(kind, value string) string {
	return fmt.Sprintf("%s:login-lock:%s:%s", s.keyPrefix, kind, tokenHash(value))
}

func ipWhitelisted(ip string, whitelist []string) bool {
	parsedIP := net.ParseIP(strings.TrimSpace(ip))
	for _, item := range whitelist {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if strings.EqualFold(item, strings.TrimSpace(ip)) {
			return true
		}
		if _, network, err := net.ParseCIDR(item); err == nil && parsedIP != nil && network.Contains(parsedIP) {
			return true
		}
	}
	return false
}

func (s *Store) idempotencyMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !requiresIdempotency(c.Request.Method, c.Request.URL.Path) {
			c.Next()
			return
		}
		identity, status, identityErr := s.idempotencyIdentity(c)
		if identityErr != nil {
			fail(c, status, identityErr.Error())
			c.Abort()
			return
		}
		key := strings.TrimSpace(c.GetHeader("Idempotency-Key"))
		if !validIdempotencyKey(key) {
			fail(c, http.StatusBadRequest, "valid Idempotency-Key header is required")
			c.Abort()
			return
		}
		body, err := readRequestBody(c.Request, idempotencyBodyLimit)
		if err != nil {
			fail(c, http.StatusRequestEntityTooLarge, "request body is too large")
			c.Abort()
			return
		}
		digest := tokenHash(c.Request.Method + "\n" + c.Request.URL.RequestURI() + "\n" + string(body))
		policy := s.loadSecurityPolicy()
		result, err := s.security.beginIdempotency(identity, key, digest, idempotencyProcessingTTL)
		if err != nil {
			switch {
			case errors.Is(err, errIdempotencyConflict):
				fail(c, http.StatusConflict, err.Error())
			case errors.Is(err, errIdempotencyRunning):
				fail(c, http.StatusConflict, err.Error())
			default:
				fail(c, http.StatusServiceUnavailable, "idempotency storage unavailable")
			}
			c.Abort()
			return
		}
		if result.replay != nil {
			replayBody, decodeErr := base64.StdEncoding.DecodeString(result.replay.Body)
			if decodeErr != nil {
				fail(c, http.StatusServiceUnavailable, "stored idempotency response is invalid")
				c.Abort()
				return
			}
			c.Header("X-Idempotent-Replay", "true")
			c.Data(result.replay.Status, result.replay.ContentType, replayBody)
			c.Abort()
			return
		}

		stopRenewal := s.security.keepIdempotencyAlive(*result.reservation, idempotencyProcessingTTL)
		defer stopRenewal()
		capture := &boundedResponseWriter{ResponseWriter: c.Writer, limit: idempotencyResponseLimit}
		c.Writer = capture
		c.Next()
		if c.Writer.Status() >= http.StatusInternalServerError || capture.overflow {
			_ = s.security.releaseIdempotency(*result.reservation)
			return
		}
		if err := s.security.completeIdempotency(*result.reservation, c.Writer.Status(), c.Writer.Header().Get("Content-Type"), capture.body.Bytes(), policy.IdempotencyTTL); err != nil {
			_ = s.security.releaseIdempotency(*result.reservation)
		}
	}
}

func (s *securityService) beginIdempotency(identity, key, digest string, processingTTL time.Duration) (idempotencyBeginResult, error) {
	owner, err := randomHex(16)
	if err != nil {
		return idempotencyBeginResult{}, err
	}
	storedKey := s.keyPrefix + ":idempotency:" + tokenHash(identity+":"+key)
	processing := idempotencyStoredResponse{Digest: digest, Owner: owner, State: "processing"}
	encoded, _ := json.Marshal(processing)
	result, err := s.redis.do("SET", storedKey, string(encoded), "NX", "EX", durationSeconds(processingTTL))
	if err == nil && result == "OK" {
		return idempotencyBeginResult{reservation: &idempotencyReservation{key: storedKey, processing: string(encoded), digest: digest}}, nil
	}
	if err != nil && !errors.Is(err, errRedisNil) {
		return idempotencyBeginResult{}, err
	}
	existingRaw, getErr := s.redis.do("GET", storedKey)
	if errors.Is(getErr, errRedisNil) {
		return s.beginIdempotency(identity, key, digest, processingTTL)
	}
	if getErr != nil {
		return idempotencyBeginResult{}, getErr
	}
	existingText, ok := existingRaw.(string)
	if !ok {
		return idempotencyBeginResult{}, errors.New("invalid idempotency state")
	}
	var existing idempotencyStoredResponse
	if json.Unmarshal([]byte(existingText), &existing) != nil || existing.Digest == "" {
		return idempotencyBeginResult{}, errors.New("invalid idempotency state")
	}
	if existing.Digest != digest {
		return idempotencyBeginResult{}, errIdempotencyConflict
	}
	if existing.State == "done" {
		return idempotencyBeginResult{replay: &existing}, nil
	}
	return idempotencyBeginResult{}, errIdempotencyRunning
}

func (s *securityService) keepIdempotencyAlive(reservation idempotencyReservation, ttl time.Duration) func() {
	stop := make(chan struct{})
	done := make(chan struct{})
	var once sync.Once
	go func() {
		defer close(done)
		interval := ttl / 3
		if interval < time.Second {
			interval = time.Second
		}
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if err := s.renewIdempotency(reservation, ttl); err != nil {
					return
				}
			}
		}
	}()
	return func() {
		once.Do(func() { close(stop) })
		<-done
	}
}

func (s *securityService) renewIdempotency(reservation idempotencyReservation, ttl time.Duration) error {
	script := `if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('EXPIRE', KEYS[1], ARGV[2]) end return 0`
	result, err := s.redis.do("EVAL", script, "1", reservation.key, reservation.processing, durationSeconds(ttl))
	if err != nil {
		return err
	}
	renewed, _ := result.(int64)
	if renewed != 1 {
		return errors.New("idempotency reservation expired")
	}
	return nil
}

func (s *securityService) completeIdempotency(reservation idempotencyReservation, status int, contentType string, body []byte, ttl time.Duration) error {
	completed := idempotencyStoredResponse{
		Body:        base64.StdEncoding.EncodeToString(body),
		ContentType: contentType,
		Digest:      reservation.digest,
		State:       "done",
		Status:      status,
	}
	encoded, _ := json.Marshal(completed)
	script := `if redis.call('GET', KEYS[1]) == ARGV[1] then
  redis.call('SET', KEYS[1], ARGV[2], 'EX', ARGV[3])
  return 1
end
return 0`
	result, err := s.redis.do("EVAL", script, "1", reservation.key, reservation.processing, string(encoded), durationSeconds(ttl))
	if err != nil {
		return err
	}
	updated, _ := result.(int64)
	if updated != 1 {
		return errors.New("idempotency reservation expired")
	}
	return nil
}

func (s *securityService) releaseIdempotency(reservation idempotencyReservation) error {
	script := `if redis.call('GET', KEYS[1]) == ARGV[1] then return redis.call('DEL', KEYS[1]) end return 0`
	_, err := s.redis.do("EVAL", script, "1", reservation.key, reservation.processing)
	return err
}

var (
	idempotentRouteRegistryMu sync.RWMutex
	idempotentRouteRegistry   = make(map[string]struct{})
)

// RegisterIdempotentCreateRoute marks POST /api/<prefix> as a high-risk
// create operation that requires the Idempotency-Key header, so generated
// CRUD modules reuse the existing duplicate-submission protection without
// editing the built-in whitelist. Built-in whitelist entries keep their
// existing behavior and take precedence. Registration is intended for
// startup wiring before the server begins serving requests.
func RegisterIdempotentCreateRoute(prefix string) {
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	if prefix == "" || strings.Contains(prefix, "/") {
		panic(fmt.Sprintf("invalid idempotent create route prefix %q: must be a single path segment", prefix))
	}
	idempotentRouteRegistryMu.Lock()
	defer idempotentRouteRegistryMu.Unlock()
	idempotentRouteRegistry[prefix] = struct{}{}
}

func requiresIdempotency(method, path string) bool {
	if method != http.MethodPost {
		return false
	}
	segments := splitAPIPath(path)
	switch {
	case len(segments) == 1 && segments[0] == "users":
		return true
	case len(segments) == 2 && segments[0] == "users" && segments[1] == "import":
		return true
	case len(segments) == 2 && segments[0] == "rbac" && (segments[1] == "departments" || segments[1] == "roles"):
		return true
	case len(segments) == 1 && segments[0] == "admin-menus":
		return true
	case len(segments) == 2 && segments[0] == "dictionaries" && (segments[1] == "types" || segments[1] == "data"):
		return true
	case len(segments) == 1 && segments[0] == "jobs":
		return true
	case len(segments) == 3 && segments[0] == "jobs" && segments[2] == "run":
		return true
	case len(segments) == 3 && segments[0] == "codegen" && segments[1] == "tables" && segments[2] == "import":
		return true
	case len(segments) == 4 && segments[0] == "codegen" && segments[1] == "configs" && segments[3] == "generate":
		return true
	case len(segments) == 1 && segments[0] == "notifications":
		return true
	case len(segments) == 2 && segments[0] == "datum" && (segments[1] == "user" || segments[1] == "notification"):
		// datum 管理侧创建（平台用户新建 / 通知新增）：与 /api 管理创建共用
		// Idempotency-Key 防重；属主语义的桌面端创建不在此列。
		return true
	case len(segments) == 1:
		idempotentRouteRegistryMu.RLock()
		_, registered := idempotentRouteRegistry[segments[0]]
		idempotentRouteRegistryMu.RUnlock()
		return registered
	default:
		return false
	}
}

func validIdempotencyKey(value string) bool {
	if len(value) < 8 || len(value) > 128 {
		return false
	}
	for _, r := range value {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("-_.:", r) {
			continue
		}
		return false
	}
	return true
}

func (s *Store) idempotencyIdentity(c *gin.Context) (string, int, error) {
	token := tokenFromRequest(c)
	claims, err := s.auth.parseAccessToken(token)
	if err != nil {
		return "", http.StatusUnauthorized, errors.New("invalid token")
	}
	blacklisted, err := s.auth.isAccessTokenBlacklisted(claims.JTI)
	if err != nil {
		return "", http.StatusServiceUnavailable, errors.New("auth storage unavailable")
	}
	if blacklisted {
		return "", http.StatusUnauthorized, errors.New("invalid token")
	}
	enabled, err := s.userAccountEnabled(claims.UserID)
	if err != nil {
		return "", http.StatusInternalServerError, err
	}
	if !enabled {
		return "", http.StatusForbidden, errors.New("account disabled")
	}
	c.Set("vben_user_id", claims.UserID)
	return "user:" + strconv.FormatInt(claims.UserID, 10), 0, nil
}

func readRequestBody(request *http.Request, limit int64) ([]byte, error) {
	if request.Body == nil {
		return []byte{}, nil
	}
	body, err := io.ReadAll(io.LimitReader(request.Body, limit+1))
	if err != nil {
		return nil, err
	}
	request.Body = io.NopCloser(bytes.NewReader(body))
	if int64(len(body)) > limit {
		return nil, errors.New("request body exceeds limit")
	}
	return body, nil
}

type boundedResponseWriter struct {
	gin.ResponseWriter
	body     bytes.Buffer
	limit    int
	overflow bool
}

func (w *boundedResponseWriter) Write(data []byte) (int, error) {
	if !w.overflow {
		remaining := w.limit - w.body.Len()
		if len(data) <= remaining {
			_, _ = w.body.Write(data)
		} else {
			w.overflow = true
			w.body.Reset()
		}
	}
	return w.ResponseWriter.Write(data)
}

func (w *boundedResponseWriter) WriteString(data string) (int, error) {
	return w.Write([]byte(data))
}

func splitAPIPath(path string) []string {
	path = strings.Trim(strings.TrimPrefix(path, "/api"), "/")
	if path == "" {
		return nil
	}
	return strings.Split(path, "/")
}

func durationSeconds(value time.Duration) string {
	seconds := int(value.Seconds())
	if seconds < 1 {
		seconds = 1
	}
	return strconv.Itoa(seconds)
}
