package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/vviveksharma/shardrelay/internal/constants"
	"github.com/vviveksharma/shardrelay/internal/dbmodels"
	"github.com/vviveksharma/shardrelay/internal/logger"
	contracts "github.com/vviveksharma/shardrelay/internal/models"
	"github.com/vviveksharma/shardrelay/internal/repository"
	"github.com/vviveksharma/shardrelay/utils"
)

var (
	// ErrUnauthorized means the credentials or token are not valid.
	ErrUnauthorized = errors.New("unauthorized")
	// ErrConflict means the tenant user_name is already taken.
	ErrConflict = repository.ErrTenantConflict
	// ErrForbidden means the caller is authenticated but not allowed to perform the action.
	ErrForbidden = errors.New("forbidden")
)

// ITenant is the business-logic contract for tenant administration and login.
type ITenant interface {
	CreateTenant(ctx context.Context, req contracts.TenantRequest) (*contracts.TenantResponse, error)
	ListTenant(ctx context.Context, tenantID string) (*contracts.ListTenantResponse, error)
	Login(ctx context.Context, req contracts.TenantRequest) (*contracts.LoginResponse, error)
	GenerateAPIKey(ctx context.Context, tenantID string) (*contracts.UpdateTenantAPIKeyResponse, error)
	// RotateAPIKey logs a tenant in with user_name/password and replaces the
	// API key on the existing tenant row.
	RotateAPIKey(ctx context.Context, req contracts.TenantRequest) (*contracts.UpdateTenantAPIKeyResponse, error)
	Logout(ctx context.Context, token string) error
	// AuthenticateToken validates a JWT and its session row, returning the tenant id.
	AuthenticateToken(ctx context.Context, token string) (string, error)
}

// TenantService implements ITenant on top of the tenant and session repositories.
type TenantService struct {
	tenantRepo  repository.ITenantRepo
	sessionRepo repository.ITenantSessionRepo
	jwtSecret   string
	sessionTTL  time.Duration
	admins      map[string]struct{}
	log         *logger.Logger
}

// NewTenantService injects the repositories, the JWT signing secret, the session
// TTL and the user_names allowed to administer tenants.
func NewTenantService(tenantRepo repository.ITenantRepo, sessionRepo repository.ITenantSessionRepo, jwtSecret string, sessionTTL time.Duration, adminUserNames []string, log *logger.Logger) *TenantService {
	if sessionTTL <= 0 {
		sessionTTL = constants.TenantSessionTTL
	}

	admins := make(map[string]struct{}, len(adminUserNames))
	for _, name := range adminUserNames {
		name = strings.TrimSpace(name)
		if name != "" {
			admins[name] = struct{}{}
		}
	}

	return &TenantService{
		tenantRepo:  tenantRepo,
		sessionRepo: sessionRepo,
		jwtSecret:   jwtSecret,
		sessionTTL:  sessionTTL,
		admins:      admins,
		log:         logger.OrNop(log),
	}
}

func (s *TenantService) CreateTenant(ctx context.Context, req contracts.TenantRequest) (*contracts.TenantResponse, error) {
	userName := strings.TrimSpace(req.Username)
	if userName == "" || strings.TrimSpace(req.Password) == "" {
		s.log.Warn("service: create tenant rejected", "reason", "missing user_name or password")
		return nil, fmt.Errorf("%w: user_name and password are required", ErrInvalidRequest)
	}

	hashedPassword, err := utils.GenerateFromPassword([]byte(req.Password))
	if err != nil {
		s.log.Error("service: hash tenant password failed", "error", err)
		return nil, fmt.Errorf("hash password: %w", err)
	}

	tenant := &dbmodels.Tenant{
		Id:       uuid.NewString(),
		UserName: userName,
		Password: string(hashedPassword),
	}
	if err := s.tenantRepo.CreateTenant(ctx, tenant); err != nil {
		if errors.Is(err, repository.ErrTenantConflict) {
			s.log.Warn("service: create tenant conflict", "user_name", userName)
			return nil, ErrConflict
		}
		s.log.Error("service: create tenant failed", "user_name", userName, "error", err)
		return nil, fmt.Errorf("create tenant: %w", err)
	}

	s.log.Info("service: tenant created", "tenant_id", tenant.Id, "user_name", userName)
	return &contracts.TenantResponse{Message: "tenant created successfully"}, nil
}

func (s *TenantService) ListTenant(ctx context.Context, tenantID string) (*contracts.ListTenantResponse, error) {
	caller, err := s.tenantRepo.GetTenantByID(ctx, tenantID)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			s.log.Warn("service: list tenants rejected", "reason", "unknown caller", "tenant_id", tenantID)
			return nil, ErrUnauthorized
		}
		s.log.Error("service: list tenants caller lookup failed", "tenant_id", tenantID, "error", err)
		return nil, fmt.Errorf("list tenants: %w", err)
	}

	if _, ok := s.admins[caller.UserName]; !ok {
		s.log.Warn("service: list tenants forbidden", "tenant_id", tenantID, "user_name", caller.UserName)
		return nil, ErrForbidden
	}

	tenants, err := s.tenantRepo.ListTenant(ctx)
	if err != nil {
		s.log.Error("service: list tenants failed", "error", err)
		return nil, fmt.Errorf("list tenants: %w", err)
	}

	items := make([]contracts.TenantSummary, 0, len(tenants))
	for _, t := range tenants {
		items = append(items, contracts.TenantSummary{
			TenantID:  t.Id,
			UserName:  t.UserName,
			CreatedAt: t.CreatedAt,
			UpdatedAt: t.UpdatedAt,
		})
	}

	return &contracts.ListTenantResponse{Tenants: items}, nil
}

func (s *TenantService) Login(ctx context.Context, req contracts.TenantRequest) (*contracts.LoginResponse, error) {
	tenant, err := s.authenticateTenant(ctx, req)
	if err != nil {
		return nil, err
	}

	token, expiresAt, err := utils.GenerateTenantJWT(tenant.Id, s.jwtSecret, s.sessionTTL)
	if err != nil {
		s.log.Error("service: generate tenant token failed", "tenant_id", tenant.Id, "error", err)
		return nil, fmt.Errorf("login: %w", err)
	}

	session := &dbmodels.TenantSession{
		SessionID: uuid.NewString(),
		TenantID:  tenant.Id,
		TokenHash: utils.HashToken(token),
		ExpiresAt: expiresAt,
	}
	if err := s.sessionRepo.CreateSession(ctx, session); err != nil {
		s.log.Error("service: create tenant session failed", "tenant_id", tenant.Id, "error", err)
		return nil, fmt.Errorf("login: %w", err)
	}

	s.log.Info("service: tenant logged in", "tenant_id", tenant.Id, "session_id", session.SessionID, "expires_at", expiresAt)
	return &contracts.LoginResponse{Token: token, ExpiresAt: expiresAt}, nil
}

// authenticateTenant verifies user_name/password and returns the tenant row.
func (s *TenantService) authenticateTenant(ctx context.Context, req contracts.TenantRequest) (*dbmodels.Tenant, error) {
	userName := strings.TrimSpace(req.Username)
	if userName == "" || strings.TrimSpace(req.Password) == "" {
		s.log.Warn("service: credentials rejected", "reason", "missing user_name or password")
		return nil, fmt.Errorf("%w: user_name and password are required", ErrInvalidRequest)
	}

	tenant, err := s.tenantRepo.GetTenantByUserName(ctx, userName)
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			s.log.Warn("service: credentials rejected", "user_name", userName, "reason", "unknown tenant")
			return nil, ErrUnauthorized
		}
		s.log.Error("service: tenant lookup failed", "user_name", userName, "error", err)
		return nil, fmt.Errorf("authenticate tenant: %w", err)
	}

	if err := utils.CompareHashAndPassword([]byte(tenant.Password), []byte(req.Password)); err != nil {
		s.log.Warn("service: credentials rejected", "user_name", userName, "reason", "wrong password")
		return nil, ErrUnauthorized
	}

	return tenant, nil
}

func (s *TenantService) GenerateAPIKey(ctx context.Context, tenantID string) (*contracts.UpdateTenantAPIKeyResponse, error) {
	if _, err := uuid.Parse(tenantID); err != nil {
		s.log.Warn("service: generate api key rejected", "tenant_id", tenantID, "reason", "invalid tenant id")
		return nil, fmt.Errorf("%w: invalid tenant id", ErrInvalidRequest)
	}

	if _, err := s.tenantRepo.GetTenantByID(ctx, tenantID); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			return nil, ErrNotFound
		}
		s.log.Error("service: generate api key tenant lookup failed", "tenant_id", tenantID, "error", err)
		return nil, fmt.Errorf("generate api key: %w", err)
	}

	return s.issueAPIKey(ctx, tenantID)
}

// RotateAPIKey logs the tenant in with credentials and updates the API key on
// the same tenant row; it never creates a new tenant.
func (s *TenantService) RotateAPIKey(ctx context.Context, req contracts.TenantRequest) (*contracts.UpdateTenantAPIKeyResponse, error) {
	tenant, err := s.authenticateTenant(ctx, req)
	if err != nil {
		s.log.Warn("service: rotate api key rejected", "user_name", strings.TrimSpace(req.Username))
		return nil, err
	}

	return s.issueAPIKey(ctx, tenant.Id)
}

func (s *TenantService) issueAPIKey(ctx context.Context, tenantID string) (*contracts.UpdateTenantAPIKeyResponse, error) {
	apiKey := utils.NewAPIKey()
	hashedKey, err := utils.GenerateFromPassword([]byte(apiKey))
	if err != nil {
		s.log.Error("service: hash api key failed", "tenant_id", tenantID, "error", err)
		return nil, fmt.Errorf("hash api key: %w", err)
	}

	if err := s.tenantRepo.UpdateAPIKey(ctx, tenantID, string(hashedKey), utils.HashAPIKey(apiKey)); err != nil {
		s.log.Error("service: persist api key failed", "tenant_id", tenantID, "error", err)
		return nil, fmt.Errorf("generate api key: %w", err)
	}

	s.log.Info("service: api key generated", "tenant_id", tenantID)
	return &contracts.UpdateTenantAPIKeyResponse{NewKey: apiKey}, nil
}

func (s *TenantService) Logout(ctx context.Context, token string) error {
	token = strings.TrimSpace(token)
	if token == "" {
		return ErrUnauthorized
	}

	if err := s.sessionRepo.RevokeSession(ctx, utils.HashToken(token)); err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			s.log.Warn("service: logout for unknown session")
			return ErrUnauthorized
		}
		s.log.Error("service: revoke session failed", "error", err)
		return fmt.Errorf("logout: %w", err)
	}

	s.log.Info("service: tenant logged out")
	return nil
}

func (s *TenantService) AuthenticateToken(ctx context.Context, token string) (string, error) {
	claims, err := utils.ParseTenantJWT(strings.TrimSpace(token), s.jwtSecret)
	if err != nil {
		s.log.Warn("service: token rejected", "reason", "invalid jwt")
		return "", ErrUnauthorized
	}

	session, err := s.sessionRepo.GetSessionByTokenHash(ctx, utils.HashToken(token))
	if err != nil {
		if errors.Is(err, repository.ErrNotFound) {
			s.log.Warn("service: token rejected", "reason", "no session")
			return "", ErrUnauthorized
		}
		s.log.Error("service: session lookup failed", "error", err)
		return "", fmt.Errorf("authenticate token: %w", err)
	}

	if session.RevokedAt != nil {
		s.log.Warn("service: token rejected", "tenant_id", session.TenantID, "reason", "session revoked")
		return "", ErrUnauthorized
	}
	if !session.ExpiresAt.After(time.Now().UTC()) {
		s.log.Warn("service: token rejected", "tenant_id", session.TenantID, "reason", "session expired")
		return "", ErrUnauthorized
	}
	if session.TenantID != claims.TenantID {
		s.log.Warn("service: token rejected", "reason", "session tenant mismatch")
		return "", ErrUnauthorized
	}

	return claims.TenantID, nil
}
