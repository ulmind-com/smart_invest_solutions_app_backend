package handler

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/smart-invest-solutions/backend/internal/domain"
	"github.com/smart-invest-solutions/backend/internal/middleware"
	"github.com/smart-invest-solutions/backend/pkg/response"
)

// AdminAccessRequestHandler handles the advisor/admin application queue.
type AdminAccessRequestHandler struct {
	service domain.AdminAccessRequestService
}

// NewAdminAccessRequestHandler creates a new AdminAccessRequestHandler.
func NewAdminAccessRequestHandler(service domain.AdminAccessRequestService) *AdminAccessRequestHandler {
	return &AdminAccessRequestHandler{service: service}
}

// statusForAdminAccessError maps a service error onto an HTTP status.
func statusForAdminAccessError(err error) int {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "not found"):
		return http.StatusNotFound
	case strings.Contains(msg, "only a super admin"):
		return http.StatusForbidden
	case strings.Contains(msg, "already waiting"),
		strings.Contains(msg, "already been reviewed"),
		strings.Contains(msg, "already been decided"),
		strings.Contains(msg, "already exists"),
		strings.Contains(msg, "already has a staff account"):
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}

// Submit files a public application to join as an advisor or an admin.
// @Summary      Apply for advisor/admin access (Public)
// @Description  Files an application to join the platform as an advisor or an admin. Public and rate limited. Nothing is created by this call and nothing is created by approving it later: no account, no Admin ID, no password, no PIN, and no credentials email. A super admin reads the application and, if they take the applicant on, creates the account by hand from Manage Admins. One open application per email address; an application previously turned down is rewritten in place when it is filed again.
// @Tags         Advisor Applications
// @Accept       json
// @Produce      json
// @Param        request  body      domain.CreateAdminAccessRequestDTO  true  "Applicant details"
// @Success      201  {object}  response.APIResponse{data=domain.AdminAccessRequest}  "Application filed"
// @Failure      400  {object}  response.APIResponse  "Invalid payload"
// @Failure      409  {object}  response.APIResponse  "An application for this email is already open, or the email already holds a staff account"
// @Failure      429  {object}  response.APIResponse  "Too many submissions — retry later"
// @Router       /admin-access-requests [post]
func (h *AdminAccessRequestHandler) Submit(c *gin.Context) {
	var dto domain.CreateAdminAccessRequestDTO
	if err := c.ShouldBindJSON(&dto); err != nil {
		response.ValidationError(c, err.Error())
		return
	}

	req, err := h.service.Submit(c.Request.Context(), &dto)
	if err != nil {
		response.Error(c, statusForAdminAccessError(err), err.Error())
		return
	}

	response.Created(c, "Application submitted — the office will be in touch", req)
}

// List returns a page of applications.
// @Summary      List advisor/admin applications (Super Admin only)
// @Description  Lists applications to join as an advisor or admin, newest first, optionally narrowed by status or a search over name, email and phone. Visible to a super admin alone — a plain admin has no business seeing who has applied to become their peer.
// @Tags         Advisor Applications
// @Produce      json
// @Param        status  query     string  false  "PENDING, REVIEWED or REJECTED; omit for all"
// @Param        search  query     string  false  "Matches name, email or phone"
// @Param        page    query     int     false  "Page number (default 1)"
// @Param        limit   query     int     false  "Page size (default 20, max 100)"
// @Success      200  {object}  response.APIResponse{data=[]domain.AdminAccessRequest}  "Applications"
// @Failure      401  {object}  response.APIResponse  "Unauthorized"
// @Failure      403  {object}  response.APIResponse  "Forbidden — super admin only"
// @Security     BearerAuth
// @Router       /admin-access-requests [get]
func (h *AdminAccessRequestHandler) List(c *gin.Context) {
	claims, ok := middleware.GetClaims(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, "unauthorized")
		return
	}

	page, _ := strconv.ParseInt(c.DefaultQuery("page", "1"), 10, 64)
	limit, _ := strconv.ParseInt(c.DefaultQuery("limit", "20"), 10, 64)

	items, total, err := h.service.List(c.Request.Context(), claims.Role, domain.AdminAccessRequestQuery{
		Status: c.Query("status"),
		Search: c.Query("search"),
		Page:   page,
		Limit:  limit,
	})
	if err != nil {
		response.Error(c, statusForAdminAccessError(err), err.Error())
		return
	}

	if page < 1 {
		page = 1
	}
	if limit < 1 || limit > 100 {
		limit = 20
	}
	response.SuccessWithPagination(c, "Applications retrieved", items, page, limit, total)
}

// GetCounts returns the per-status tallies for the whole queue.
// @Summary      Count advisor/admin applications (Super Admin only)
// @Description  Tallies every status across the whole queue, regardless of the status being viewed, so the badge and the tab counts hold still while the reader moves between them.
// @Tags         Advisor Applications
// @Produce      json
// @Success      200  {object}  response.APIResponse{data=domain.AdminAccessRequestCounts}  "Counts"
// @Failure      401  {object}  response.APIResponse  "Unauthorized"
// @Failure      403  {object}  response.APIResponse  "Forbidden — super admin only"
// @Security     BearerAuth
// @Router       /admin-access-requests/counts [get]
func (h *AdminAccessRequestHandler) GetCounts(c *gin.Context) {
	claims, ok := middleware.GetClaims(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, "unauthorized")
		return
	}

	counts, err := h.service.GetCounts(c.Request.Context(), claims.Role)
	if err != nil {
		response.Error(c, statusForAdminAccessError(err), err.Error())
		return
	}
	response.Success(c, "Counts retrieved", counts)
}

// GetByID returns one application.
// @Summary      Get an advisor/admin application (Super Admin only)
// @Tags         Advisor Applications
// @Produce      json
// @Param        id   path      string  true  "Application ID"
// @Success      200  {object}  response.APIResponse{data=domain.AdminAccessRequest}  "Application"
// @Failure      401  {object}  response.APIResponse  "Unauthorized"
// @Failure      403  {object}  response.APIResponse  "Forbidden — super admin only"
// @Failure      404  {object}  response.APIResponse  "Not found"
// @Security     BearerAuth
// @Router       /admin-access-requests/{id} [get]
func (h *AdminAccessRequestHandler) GetByID(c *gin.Context) {
	claims, ok := middleware.GetClaims(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, "unauthorized")
		return
	}

	req, err := h.service.GetByID(c.Request.Context(), claims.Role, c.Param("id"))
	if err != nil {
		response.Error(c, statusForAdminAccessError(err), err.Error())
		return
	}
	response.Success(c, "Application retrieved", req)
}

// MarkReviewed records that the super admin has dealt with an application.
// @Summary      Mark an application reviewed (Super Admin only)
// @Description  Records that this application has been dealt with. It creates nothing — no account, no Admin ID, no password, no PIN. If the applicant is being taken on, the account is created separately from Manage Admins, where the super admin chooses the ID, the PIN and the validity period. Only a pending application can be decided, so two super admins acting at once cannot both succeed.
// @Tags         Advisor Applications
// @Accept       json
// @Produce      json
// @Param        id       path      string                                 true   "Application ID"
// @Param        request  body      domain.ReviewAdminAccessRequestDTO     false  "Optional note"
// @Success      200  {object}  response.APIResponse{data=domain.AdminAccessRequest}  "Marked reviewed"
// @Failure      401  {object}  response.APIResponse  "Unauthorized"
// @Failure      403  {object}  response.APIResponse  "Forbidden — super admin only"
// @Failure      404  {object}  response.APIResponse  "Not found"
// @Failure      409  {object}  response.APIResponse  "Already decided"
// @Security     BearerAuth
// @Router       /admin-access-requests/{id}/review [put]
func (h *AdminAccessRequestHandler) MarkReviewed(c *gin.Context) {
	claims, ok := middleware.GetClaims(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, "unauthorized")
		return
	}

	// An empty body is a perfectly good "reviewed, no note".
	var dto domain.ReviewAdminAccessRequestDTO
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&dto); err != nil {
			response.ValidationError(c, err.Error())
			return
		}
	}

	req, err := h.service.MarkReviewed(c.Request.Context(), claims.Role, claims.UserID.Hex(), c.Param("id"), &dto)
	if err != nil {
		response.Error(c, statusForAdminAccessError(err), err.Error())
		return
	}
	response.Success(c, "Application marked as reviewed", req)
}

// Reject turns an application down.
// @Summary      Reject an advisor/admin application (Super Admin only)
// @Description  Turns the application down with an optional reason. Nothing is emailed to the applicant: contacting them is the office's own job, and the reason is recorded here for the super admin's reference.
// @Tags         Advisor Applications
// @Accept       json
// @Produce      json
// @Param        id       path      string                                 true   "Application ID"
// @Param        request  body      domain.RejectAdminAccessRequestDTO     false  "Optional reason"
// @Success      200  {object}  response.APIResponse{data=domain.AdminAccessRequest}  "Rejected"
// @Failure      401  {object}  response.APIResponse  "Unauthorized"
// @Failure      403  {object}  response.APIResponse  "Forbidden — super admin only"
// @Failure      404  {object}  response.APIResponse  "Not found"
// @Failure      409  {object}  response.APIResponse  "Already decided"
// @Security     BearerAuth
// @Router       /admin-access-requests/{id}/reject [put]
func (h *AdminAccessRequestHandler) Reject(c *gin.Context) {
	claims, ok := middleware.GetClaims(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, "unauthorized")
		return
	}

	var dto domain.RejectAdminAccessRequestDTO
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&dto); err != nil {
			response.ValidationError(c, err.Error())
			return
		}
	}

	req, err := h.service.Reject(c.Request.Context(), claims.Role, claims.UserID.Hex(), c.Param("id"), &dto)
	if err != nil {
		response.Error(c, statusForAdminAccessError(err), err.Error())
		return
	}
	response.Success(c, "Application rejected", req)
}

// Delete removes an application outright.
// @Summary      Delete an advisor/admin application (Super Admin only)
// @Description  Removes the application for good — for clearing spam, which a public form attracts. Deleting frees the email address to apply again.
// @Tags         Advisor Applications
// @Produce      json
// @Param        id   path      string  true  "Application ID"
// @Success      200  {object}  response.APIResponse  "Deleted"
// @Failure      401  {object}  response.APIResponse  "Unauthorized"
// @Failure      403  {object}  response.APIResponse  "Forbidden — super admin only"
// @Failure      404  {object}  response.APIResponse  "Not found"
// @Security     BearerAuth
// @Router       /admin-access-requests/{id} [delete]
func (h *AdminAccessRequestHandler) Delete(c *gin.Context) {
	claims, ok := middleware.GetClaims(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, "unauthorized")
		return
	}

	if err := h.service.Delete(c.Request.Context(), claims.Role, c.Param("id")); err != nil {
		response.Error(c, statusForAdminAccessError(err), err.Error())
		return
	}
	response.Success(c, "Application deleted", nil)
}
