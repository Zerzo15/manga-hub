package handler

// controller and service
import (
	"net/http"
	"strings"


	"mangahub/internal/auth"
	"mangahub/internal/models"
	"mangahub/internal/repo"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

type AuthHandler struct {
	userRepo   *repo.UserRepository
	jwtService *auth.JWTService
	reserved   map[string]bool
}

// SetReservedUsernames blocks public registration of these names (the admin accounts).
func (h *AuthHandler) SetReservedUsernames(names map[string]bool) { h.reserved = names }

// SeedAdmins creates each admin account that does not exist yet, so the name is never
// claimable through open registration. It returns the names it created.
func SeedAdmins(userRepo *repo.UserRepository, admins map[string]bool, password string) ([]string, error) {
	var created []string
	for name := range admins {
		exists, err := userRepo.ExistsByName(name)
		if err != nil {
			return created, err
		}
		if exists {
			continue
		}
		hash, err := bcrypt.GenerateFromPassword([]byte(password), 12)
		if err != nil {
			return created, err
		}
		if _, err := userRepo.Create(name, string(hash)); err != nil {
			return created, err
		}
		created = append(created, name)
	}
	return created, nil
}

func NewAuthHandler(userRepo *repo.UserRepository, jwtService *auth.JWTService) *AuthHandler {
	return &AuthHandler{
		userRepo:   userRepo,
		jwtService: jwtService,
	}
}

func (h *AuthHandler) Register(c *gin.Context) {
	var req models.AuthRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "username and password is required"})
		return
	}

	if h.reserved[strings.ToLower(strings.TrimSpace(req.Username))] {
		c.JSON(http.StatusConflict, gin.H{"error": "username reserved"})
		return
	}

	checker, err := h.userRepo.ExistsByName(req.Username)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "database error"})
		return
	}
	if checker {
		c.JSON(http.StatusConflict, gin.H{"error": "username in used"})
		return
	}

	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(req.Password), 12)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to hashed the password"})
		return
	}

	id, err := h.userRepo.Create(req.Username, string(hashedPassword))
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "registering error"})
		return
	}

	c.JSON(http.StatusCreated, gin.H{"user_id": id, "username": req.Username})
}

func (h *AuthHandler) Login(c *gin.Context) {
	var req models.AuthRequest

	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "username and password is required"})
		return
	}

	user, err := h.userRepo.GetByUsername(req.Username)
	if err != nil || bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(req.Password)) != nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "wrong username or password"})
		return
	}

	tokenString, err := h.jwtService.GenerateToken(user.ID, user.Username)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "error creating token"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"username": user.Username,
		"token":    tokenString,
	})
}
