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

// PolicyRequestHandler handles HTTP requests for the policy approval queue.
type PolicyRequestHandler struct {
	service domain.PolicyRequestService
}

// NewPolicyRequestHandler creates a new PolicyRequestHandler.
func NewPolicyRequestHandler(service domain.PolicyRequestService) *PolicyRequestHandler {
	return &PolicyRequestHandler{service: service}
}

// statusForPolicyRequestError maps a service error onto an HTTP status.
//
// "not found" is deliberately also what an admin reaching into another agency gets back, so the
// status has to follow the message rather than the cause — see loadForDecision.
func statusForPolicyRequestError(err error) int {
	msg := strings.ToLower(err.Error())
	switch {
	case strings.Contains(msg, "not found"):
		return http.StatusNotFound
	case strings.Contains(msg, "only a client"),
		strings.Contains(msg, "only agency staff"),
		strings.Contains(msg, "only the client"):
		return http.StatusForbidden
	case strings.Contains(msg, "already been decided"),
		strings.Contains(msg, "already have a pending request"):
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}

// Submit lets a client ask to be put on a catalog product.
// @Summary      Request a product (Client)
// @Description  Files a request for a product from the catalog. The client names only the product and an optional note — the product must be currently offered and visible to this client, and everything else on the request (product details, the client's agency) is taken from the server's own reading of the catalog and the caller's account. One open request per product: asking again while one is pending is rejected. Agency staff file policies directly and cannot use this endpoint.
// @Tags         Policy Requests
// @Accept       json
// @Produce      json
// @Param        request  body      domain.CreatePolicyRequestDTO  true  "Product to request"
// @Success      201  {object}  response.APIResponse{data=domain.PolicyRequest}  "Request submitted"
// @Failure      400  {object}  response.APIResponse  "Invalid payload, or the product is not offered"
// @Failure      401  {object}  response.APIResponse  "Unauthorized"
// @Failure      403  {object}  response.APIResponse  "Forbidden — clients only"
// @Failure      404  {object}  response.APIResponse  "Product not found, or not visible to this client"
// @Failure      409  {object}  response.APIResponse  "A request for this product is already pending"
// @Security     BearerAuth
// @Router       /policy-requests [post]
func (h *PolicyRequestHandler) Submit(c *gin.Context) {
	claims, ok := middleware.GetClaims(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, "unauthorized")
		return
	}

	var dto domain.CreatePolicyRequestDTO
	if err := c.ShouldBindJSON(&dto); err != nil {
		response.ValidationError(c, err.Error())
		return
	}

	req, err := h.service.Submit(c.Request.Context(), claims.Role, claims.UserID.Hex(), &dto)
	if err != nil {
		response.Error(c, statusForPolicyRequestError(err), err.Error())
		return
	}

	response.Created(c, "Request submitted — your advisor will be in touch", req)
}

// List returns the caller's own requests, or the agency inbox for staff.
// @Summary      Policy requests
// @Description  A client receives their own requests; agency staff receive the inbox of requests from their clients, each row carrying who asked. A super_admin sees the whole platform and may narrow with `agency_id` (or 'unassigned' for clients with no agency); a plain admin only ever sees their own agency, whatever is sent.
// @Tags         Policy Requests
// @Produce      json
// @Param        status     query     string  false  "Narrow to one status"  Enums(PENDING, APPROVED, REJECTED, CANCELLED)
// @Param        agency_id  query     string  false  "Super admin only: narrow to one Agency ID, or 'unassigned'. Ignored for a client or a plain admin."
// @Param        page       query     int     false  "Page number (default 1)"
// @Param        limit      query     int     false  "Rows per page (default 20, max 100)"
// @Success      200  {object}  response.PaginatedResponse{data=[]domain.PolicyRequestWithClient}  "Requests retrieved"
// @Failure      401  {object}  response.APIResponse  "Unauthorized"
// @Security     BearerAuth
// @Router       /policy-requests [get]
func (h *PolicyRequestHandler) List(c *gin.Context) {
	claims, ok := middleware.GetClaims(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, "unauthorized")
		return
	}

	page, _ := strconv.ParseInt(c.DefaultQuery("page", "1"), 10, 64)
	limit, _ := strconv.ParseInt(c.DefaultQuery("limit", "20"), 10, 64)

	rows, total, err := h.service.List(c.Request.Context(), claims.Role, claims.UserID.Hex(), domain.PolicyRequestQuery{
		AgencyID: c.Query("agency_id"),
		Status:   c.Query("status"),
		Page:     page,
		Limit:    limit,
	})
	if err != nil {
		response.Error(c, statusForPolicyRequestError(err), err.Error())
		return
	}

	response.SuccessWithPagination(c, "Requests retrieved successfully", rows, page, limit, total)
}

// GetCounts returns the status tallies for the caller's scope.
// @Summary      Policy request counts
// @Description  How many requests are pending, approved and rejected in the caller's scope — the inbox badge. The tallies cover the whole scope rather than a page, so they do not move as the list is paged or filtered.
// @Tags         Policy Requests
// @Produce      json
// @Param        agency_id  query     string  false  "Super admin only: narrow to one Agency ID, or 'unassigned'."
// @Success      200  {object}  response.APIResponse{data=domain.PolicyRequestCounts}  "Counts retrieved"
// @Failure      401  {object}  response.APIResponse  "Unauthorized"
// @Security     BearerAuth
// @Router       /policy-requests/counts [get]
func (h *PolicyRequestHandler) GetCounts(c *gin.Context) {
	claims, ok := middleware.GetClaims(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, "unauthorized")
		return
	}

	counts, err := h.service.GetCounts(c.Request.Context(), claims.Role, claims.UserID.Hex(), domain.PolicyRequestQuery{
		AgencyID: c.Query("agency_id"),
	})
	if err != nil {
		response.Error(c, statusForPolicyRequestError(err), err.Error())
		return
	}

	response.Success(c, "Counts retrieved successfully", counts)
}

// Approve records that the advisor has taken the request on.
// @Summary      Approve a policy request (Agency staff)
// @Description  Marks a pending request approved. `record_kind` and `record_id` link the policy or deposit the approval produced — send both or neither. When sent they are verified: the kind must be the one the product's category is filed as (Life→life, Health→health, General→motor, FD→deposit), the record must exist, and it must belong to the client who asked. A MutualFund product has no record on this platform, so such a request is approved without a link. Only a pending request can be decided — a second decision on the same request is rejected rather than overwriting the first.
// @Tags         Policy Requests
// @Accept       json
// @Produce      json
// @Param        id       path      string                            true   "Request ID"
// @Param        request  body      domain.ApprovePolicyRequestDTO    false  "The record filed, and any notes"
// @Success      200  {object}  response.APIResponse{data=domain.PolicyRequest}  "Request approved"
// @Failure      400  {object}  response.APIResponse  "Invalid payload or record link"
// @Failure      401  {object}  response.APIResponse  "Unauthorized"
// @Failure      403  {object}  response.APIResponse  "Forbidden — agency staff only"
// @Failure      404  {object}  response.APIResponse  "Request not found, or outside the caller's agency"
// @Failure      409  {object}  response.APIResponse  "Already decided"
// @Security     BearerAuth
// @Router       /policy-requests/{id}/approve [put]
func (h *PolicyRequestHandler) Approve(c *gin.Context) {
	claims, ok := middleware.GetClaims(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, "unauthorized")
		return
	}

	// The body is optional: approving with no record and no notes is a valid decision.
	var dto domain.ApprovePolicyRequestDTO
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&dto); err != nil {
			response.ValidationError(c, err.Error())
			return
		}
	}

	req, err := h.service.Approve(c.Request.Context(), claims.Role, claims.UserID.Hex(), c.Param("id"), &dto)
	if err != nil {
		response.Error(c, statusForPolicyRequestError(err), err.Error())
		return
	}

	response.Success(c, "Request approved", req)
}

// Reject declines a request, with a reason the client reads.
// @Summary      Reject a policy request (Agency staff)
// @Description  Declines a pending request. The reason is stored on the request and shown to the client. Only a pending request can be decided.
// @Tags         Policy Requests
// @Accept       json
// @Produce      json
// @Param        id       path      string                          true   "Request ID"
// @Param        request  body      domain.RejectPolicyRequestDTO   false  "Reason shown to the client"
// @Success      200  {object}  response.APIResponse{data=domain.PolicyRequest}  "Request rejected"
// @Failure      401  {object}  response.APIResponse  "Unauthorized"
// @Failure      403  {object}  response.APIResponse  "Forbidden — agency staff only"
// @Failure      404  {object}  response.APIResponse  "Request not found, or outside the caller's agency"
// @Failure      409  {object}  response.APIResponse  "Already decided"
// @Security     BearerAuth
// @Router       /policy-requests/{id}/reject [put]
func (h *PolicyRequestHandler) Reject(c *gin.Context) {
	claims, ok := middleware.GetClaims(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, "unauthorized")
		return
	}

	var dto domain.RejectPolicyRequestDTO
	if c.Request.ContentLength > 0 {
		if err := c.ShouldBindJSON(&dto); err != nil {
			response.ValidationError(c, err.Error())
			return
		}
	}

	req, err := h.service.Reject(c.Request.Context(), claims.Role, claims.UserID.Hex(), c.Param("id"), &dto)
	if err != nil {
		response.Error(c, statusForPolicyRequestError(err), err.Error())
		return
	}

	response.Success(c, "Request rejected", req)
}

// Cancel withdraws the caller's own pending request.
// @Summary      Withdraw a policy request (Client)
// @Description  Withdraws the caller's own request, and only while it is still pending. A request that has already been decided cannot be withdrawn.
// @Tags         Policy Requests
// @Produce      json
// @Param        id   path      string  true  "Request ID"
// @Success      200  {object}  response.APIResponse{data=domain.PolicyRequest}  "Request withdrawn"
// @Failure      400  {object}  response.APIResponse  "Nothing pending to withdraw"
// @Failure      401  {object}  response.APIResponse  "Unauthorized"
// @Failure      403  {object}  response.APIResponse  "Forbidden — clients only"
// @Security     BearerAuth
// @Router       /policy-requests/{id}/cancel [put]
func (h *PolicyRequestHandler) Cancel(c *gin.Context) {
	claims, ok := middleware.GetClaims(c)
	if !ok {
		response.Error(c, http.StatusUnauthorized, "unauthorized")
		return
	}

	req, err := h.service.Cancel(c.Request.Context(), claims.Role, claims.UserID.Hex(), c.Param("id"))
	if err != nil {
		response.Error(c, statusForPolicyRequestError(err), err.Error())
		return
	}

	response.Success(c, "Request withdrawn", req)
}
