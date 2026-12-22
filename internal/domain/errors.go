package domain

import "errors"

var (
	ErrUserNotFound         = errors.New("user not found")
	ErrProfileNotFound      = errors.New("profile not found")
	ErrEmptyUserID          = errors.New("user id must not be empty")
	ErrSelfMatch            = errors.New("cannot create match with yourself")
	ErrEmptyInterest        = errors.New("interest must not be empty")
	ErrSelfReaction         = errors.New("cannot react to yourself")
	ErrInvalidReactionType  = errors.New("invalid reaction type")
	ErrInvalidProfileEdit   = errors.New("invalid profile edit")
	ErrProfileForbidden     = errors.New("profile edit forbidden")
	ErrVersionConflict      = errors.New("profile version conflict")
	ErrNotReady             = errors.New("backend not ready")
	ErrOverloaded           = errors.New("backend overloaded")
	ErrTransactionRetryable = errors.New("transaction can be retried")
	ErrCommitUnconfirmed    = errors.New("commit outcome is unknown")
)

var ErrRankingProfileUnsupported = errors.New("profile interests cannot be represented by ranking")
