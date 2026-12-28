package shamir

import "errors"

var (
	ErrInvalidThreshold = errors.New("shamir: threshold must be at least 2")
	ErrInvalidTotal     = errors.New("shamir: total shares must be at least equal to threshold")

	// ErrSecretTooLarge is returned when the secret exceeds the field size
	// or the 65535-byte serialized length limit.
	ErrSecretTooLarge = errors.New("shamir: secret is too large for the field")

	ErrInsufficientShares = errors.New("shamir: insufficient shares for reconstruction")
	ErrDuplicateShares    = errors.New("shamir: duplicate share indices detected")
	ErrInvalidShareFormat = errors.New("shamir: invalid share format")
	ErrUnsupportedVersion = errors.New("shamir: unsupported share version")
	ErrInvalidShareX      = errors.New("shamir: share X coordinate must be non-zero")
	ErrEmptySecret        = errors.New("shamir: secret cannot be empty")
	ErrInconsistentShares = errors.New("shamir: shares have inconsistent threshold, total or secret length values")
	ErrVerificationFailed = errors.New("shamir: share verification failed")
)
