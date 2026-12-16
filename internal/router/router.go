package router

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/smart-invest-solutions/backend/internal/config"
	"github.com/smart-invest-solutions/backend/internal/database"
	"github.com/smart-invest-solutions/backend/internal/domain"
	"github.com/smart-invest-solutions/backend/internal/handler"
	"github.com/smart-invest-solutions/backend/internal/middleware"
	"github.com/smart-invest-solutions/backend/internal/repository"
	"github.com/smart-invest-solutions/backend/internal/service"
	"github.com/smart-invest-solutions/backend/pkg/email"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"

	_ "github.com/smart-invest-solutions/backend/docs" // Swagger generated docs
)

// Setup initializes the Gin router with all routes and middleware.
func Setup(db *database.MongoDB, cfg *config.Config) *gin.Engine {
	router := gin.New()

	// Caps the total size Gin will buffer for a multipart/form-data request (document/brochure
	// uploads) — without this, an authenticated client can send an arbitrarily large file and force
	// the server to read the whole thing into memory (io.ReadAll in the storage service has no
	// bound of its own), a straightforward memory-exhaustion DoS vector.
	router.MaxMultipartMemory = 10 << 20 // 10 MiB

	// Global middleware
	router.Use(middleware.Recovery())
	router.Use(middleware.RequestLogger())
	router.Use(middleware.CORS())

	// Health check & ping endpoints — supports both GET and HEAD so monitoring tools
	// (UptimeRobot, Pingdom, Render health checks) that send HEAD requests never receive a 404.
	healthCheckHandler := func(c *gin.Context) {
		if err := db.HealthCheck(c.Request.Context()); err != nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"status":  "unhealthy",
				"message": "Database connection failed",
			})
			return
		}
		c.JSON(http.StatusOK, gin.H{
			"status":  "healthy",
			"message": "Smart Invest Solutions API is running",
		})
	}
	router.GET("/health", healthCheckHandler)
	router.HEAD("/health", healthCheckHandler)

	rootHandler := func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"status":  "healthy",
			"message": "Smart Invest Solutions API is running",
		})
	}
	router.GET("/", rootHandler)
	router.HEAD("/", rootHandler)

	// Swagger Documentation UI — visit /swagger/index.html. Development only.
	//
	// The spec names every route, its parameters and its role requirements, including the admin and
	// super admin ones. Served publicly it is a map of the whole attack surface handed to anyone who
	// asks, which is worth avoiding on a platform holding clients' policies and premiums. The route
	// is therefore not registered in production at all, so it 404s rather than existing unlisted.
	if !cfg.IsProduction() {
		url := ginSwagger.URL("/swagger/doc.json")
		router.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler, url))
		router.HEAD("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler, url))
		router.GET("/swagger", func(c *gin.Context) {
			c.Redirect(http.StatusMovedPermanently, "/swagger/index.html")
		})
		router.HEAD("/swagger", func(c *gin.Context) {
			c.Redirect(http.StatusMovedPermanently, "/swagger/index.html")
		})
	}

	// Initialize Email & Storage services
	emailSvc := email.NewResendService(cfg)
	storageSvc := service.NewStorageService(cfg)

	// Initialize Repositories
	userRepo := repository.NewUserRepository(db.Database)
	accessReqRepo := repository.NewAccessRequestRepository(db.Database)
	adminAccessReqRepo := repository.NewAdminAccessRequestRepository(db.Database)
	passResetRepo := repository.NewPasswordResetRepository(db.Database)
	familyMemberRepo := repository.NewFamilyMemberRepository(db.Database)
	generalInsuranceRepo := repository.NewGeneralInsuranceRepository(db.Database)
	documentRepo := repository.NewDocumentRepository(db.Database)
	lifeInsuranceRepo := repository.NewLifeInsuranceRepository(db.Database)
	importedPolicyRepo := repository.NewImportedPolicyRepository(db.Database)
	importedDepositRepo := repository.NewImportedDepositRepository(db.Database)
	fixedDepositRepo := repository.NewFixedDepositRepository(db.Database)
	healthInsuranceRepo := repository.NewHealthInsuranceRepository(db.Database)
	supportTicketRepo := repository.NewSupportTicketRepository(db.Database)
	productRepo := repository.NewProductRepository(db.Database)
	calculatorRepo := repository.NewCalculatorSettingsRepository(db.Database)
	referralRepo := repository.NewReferralRepository(db.Database)
	clientMapRepo := repository.NewClientMapRepository(db.Database)
	productAccessRepo := repository.NewClientProductAccessRepository(db.Database)
	renewalRepo := repository.NewRenewalRepository(db.Database)
	announcementRepo := repository.NewAnnouncementRepository(db.Database)
	policyRequestRepo := repository.NewPolicyRequestRepository(db.Database)
	emailVerifRepo := repository.NewEmailVerificationRepository(db.Database)
	reminderLogRepo := repository.NewReminderLogRepository(db.Database)

	// Initialize Services
	userSvcConcrete := service.NewUserService(userRepo, cfg, emailSvc)
	if setter, ok := userSvcConcrete.(interface {
		SetCascadeDependencies(domain.FamilyMemberRepository, domain.GeneralInsuranceRepository, domain.DocumentRepository, domain.LifeInsuranceRepository, domain.FixedDepositRepository, domain.HealthInsuranceRepository, domain.SupportTicketRepository, domain.AccessRequestRepository, domain.EmailVerificationRepository, service.StorageService)
	}); ok {
		setter.SetCascadeDependencies(familyMemberRepo, generalInsuranceRepo, documentRepo, lifeInsuranceRepo, fixedDepositRepo, healthInsuranceRepo, supportTicketRepo, accessReqRepo, emailVerifRepo, storageSvc)
	}
	if setter, ok := userSvcConcrete.(interface {
		SetReferralRepository(domain.ReferralRepository)
	}); ok {
		setter.SetReferralRepository(referralRepo)
	}
	if setter, ok := userSvcConcrete.(interface {
		SetProductAccessRepository(domain.ClientProductAccessRepository)
	}); ok {
		setter.SetProductAccessRepository(productAccessRepo)
	}
	userService := userSvcConcrete

	accessReqService := service.NewAccessRequestService(accessReqRepo, userRepo, userService, emailSvc, referralRepo)
	adminAccessReqService := service.NewAdminAccessRequestService(adminAccessReqRepo, userRepo)
	passResetService := service.NewPasswordResetService(passResetRepo, userRepo, emailSvc)
	emailVerifService := service.NewEmailVerificationService(emailVerifRepo, userRepo, accessReqRepo, emailSvc)
	familyMemberService := service.NewFamilyMemberService(familyMemberRepo, userRepo, lifeInsuranceRepo, healthInsuranceRepo, fixedDepositRepo)
	generalInsuranceService := service.NewGeneralInsuranceService(generalInsuranceRepo, userRepo)
	documentService := service.NewDocumentService(documentRepo, storageSvc, userRepo)
	lifeInsuranceService := service.NewLifeInsuranceService(lifeInsuranceRepo, userRepo, familyMemberRepo)
	if setter, ok := lifeInsuranceService.(interface{ SetEmailService(email.EmailService) }); ok {
		setter.SetEmailService(emailSvc)
	}
	fixedDepositService := service.NewFixedDepositService(fixedDepositRepo, userRepo, familyMemberRepo)
	healthInsuranceService := service.NewHealthInsuranceService(healthInsuranceRepo, userRepo, familyMemberRepo)
	supportTicketService := service.NewSupportTicketService(supportTicketRepo, userRepo)
	// The catalog is platform-wide; this is what makes one client's Products tab differ from
	// another's, so the product service cannot be built without it.
	productAccessService := service.NewClientProductAccessService(productAccessRepo, userRepo, productRepo)
	productService := service.NewProductService(productRepo, storageSvc, productAccessService, productAccessRepo)
	if setter, ok := lifeInsuranceService.(interface {
		SetProductCatalog(domain.ProductRepository, domain.ClientProductAccessService)
	}); ok {
		setter.SetProductCatalog(productRepo, productAccessService)
	}
	if setter, ok := healthInsuranceService.(interface {
		SetProductCatalog(domain.ProductRepository, domain.ClientProductAccessService)
	}); ok {
		setter.SetProductCatalog(productRepo, productAccessService)
	}
	if setter, ok := generalInsuranceService.(interface {
		SetProductCatalog(domain.ProductRepository, domain.ClientProductAccessService)
	}); ok {
		setter.SetProductCatalog(productRepo, productAccessService)
	}
	dashboardService := service.NewDashboardService(userRepo, familyMemberRepo, lifeInsuranceRepo, healthInsuranceRepo, generalInsuranceRepo, fixedDepositRepo, accessReqRepo)
	if setter, ok := dashboardService.(interface {
		SetImportedRepos(domain.ImportedPolicyRepository, domain.ImportedDepositRepository)
	}); ok {
		setter.SetImportedRepos(importedPolicyRepo, importedDepositRepo)
	}
	reportService := service.NewReportService(userRepo, familyMemberRepo, lifeInsuranceRepo, healthInsuranceRepo, generalInsuranceRepo, fixedDepositRepo)
	agencySyncService := service.NewAgencySyncService(lifeInsuranceRepo, importedPolicyRepo, fixedDepositRepo, importedDepositRepo, familyMemberRepo, userRepo)
	if setter, ok := agencySyncService.(interface{ SetEmailService(email.EmailService) }); ok {
		setter.SetEmailService(emailSvc)
	}
	calculatorService := service.NewCalculatorService(calculatorRepo)
	referralService := service.NewReferralService(referralRepo, userRepo)
	clientMapService := service.NewClientMapService(clientMapRepo, userRepo)
	renewalService := service.NewRenewalService(renewalRepo, userRepo)
	announcementService := service.NewAnnouncementService(announcementRepo, userRepo, storageSvc)
	policyRequestService := service.NewPolicyRequestService(
		policyRequestRepo, productRepo, userRepo, productAccessService,
		lifeInsuranceRepo, healthInsuranceRepo, generalInsuranceRepo, fixedDepositRepo,
	)
	cronService := service.NewCronService(userRepo, userService, renewalService, emailSvc)
	if setter, ok := cronService.(interface {
		SetReminderLog(domain.ReminderLogRepository)
	}); ok {
		setter.SetReminderLog(reminderLogRepo)
	}

	// Initialize Handlers
	userHandler := handler.NewUserHandler(userService, passResetService)
	accessReqHandler := handler.NewAccessRequestHandler(accessReqService)
	adminAccessReqHandler := handler.NewAdminAccessRequestHandler(adminAccessReqService)
	emailVerifHandler := handler.NewEmailVerificationHandler(emailVerifService)
	familyMemberHandler := handler.NewFamilyMemberHandler(familyMemberService)
	generalInsuranceHandler := handler.NewGeneralInsuranceHandler(generalInsuranceService)
	documentHandler := handler.NewDocumentHandler(documentService)
	lifeInsuranceHandler := handler.NewLifeInsuranceHandler(lifeInsuranceService)
	fixedDepositHandler := handler.NewFixedDepositHandler(fixedDepositService)
	healthInsuranceHandler := handler.NewHealthInsuranceHandler(healthInsuranceService)
	supportTicketHandler := handler.NewSupportTicketHandler(supportTicketService)
	productHandler := handler.NewProductHandler(productService)
	dashboardHandler := handler.NewDashboardHandler(dashboardService)
	reportHandler := handler.NewReportHandler(reportService)
	agencySyncHandler := handler.NewAgencySyncHandler(agencySyncService)
	calculatorHandler := handler.NewCalculatorHandler(calculatorService)
	referralHandler := handler.NewReferralHandler(referralService)
	clientMapHandler := handler.NewClientMapHandler(clientMapService)
	renewalHandler := handler.NewRenewalHandler(renewalService)
	announcementHandler := handler.NewAnnouncementHandler(announcementService)
	productAccessHandler := handler.NewClientProductAccessHandler(productAccessService)
	policyRequestHandler := handler.NewPolicyRequestHandler(policyRequestService)
	cronHandler := handler.NewCronHandler(cronService, cfg)

	// API v1 routes
	v1 := router.Group("/api/v1")
	{
		v1.GET("/health", healthCheckHandler)
		v1.HEAD("/health", healthCheckHandler)

		// User routes
		users := v1.Group("/users")
		{
			// Public routes
			users.POST("/register", middleware.RateLimit(10, time.Minute), userHandler.Register)
			users.POST("/login", middleware.RateLimit(25, time.Minute), userHandler.Login)
			users.POST("/verify-email-otp", middleware.RateLimit(15, time.Minute), emailVerifHandler.VerifyEmailOTP)
			users.POST("/resend-email-otp", middleware.RateLimit(5, time.Minute), emailVerifHandler.ResendEmailOTP)
			// Rate limited per IP: this endpoint tells the caller whether an address is registered,
			// which is deliberate (see domain.UnknownAccountError) but must not be usable to test
			// addresses in bulk. Six a minute is far more than a person resetting their own password
			// needs, and far less than enumeration needs to be worth doing.
			users.POST("/forgot-password",
				middleware.RateLimit(6, time.Minute),
				userHandler.ForgotPassword)
			users.POST("/verify-otp", middleware.RateLimit(15, time.Minute), userHandler.VerifyOTP)
			users.POST("/reset-password", middleware.RateLimit(10, time.Minute), userHandler.ResetPassword)

			// Protected routes (Require Login)
			users.Use(middleware.RequireAuth(cfg, userRepo))

			users.GET("/me", userHandler.GetProfile)
			users.GET("/me/advisor", userHandler.GetMyAdvisor)
			users.PUT("/me", userHandler.UpdateProfile)
			users.DELETE("/me", userHandler.DeleteMyAccount)
			users.PUT("/change-password", userHandler.ChangePassword)
			users.PUT("/change-pin", userHandler.ChangePIN)
			users.POST("/logout", userHandler.Logout)

			// Admin only routes — GetByID/Update let staff look up or edit another account
			// (e.g. ClientDetailScreen), so they must never be reachable by a plain client.
			adminOnly := users.Group("")
			adminOnly.Use(middleware.RequireRole("admin"))
			{
				adminOnly.GET("", userHandler.GetAll)
				adminOnly.GET("/:id", userHandler.GetByID)
				adminOnly.PUT("/:id", userHandler.Update)
				adminOnly.DELETE("/:id", userHandler.Delete)
				// Which catalog products this one client sees. Hangs off the client rather than off
				// /products because it is a property of the client, not of a product.
				adminOnly.GET("/:id/product-access", productAccessHandler.Get)
				adminOnly.PUT("/:id/product-access", productAccessHandler.Set)
			}
		}

		// Client map — the agency's client/policy table, with the admin behind each client and
		// whether that client is actually on the app. Its own group rather than a path under
		// /users, which is a per-account resource: this is one read-only cross-account view.
		clientMap := v1.Group("/client-map")
		{
			clientMap.Use(middleware.RequireAuth(cfg, userRepo))
			clientMap.Use(middleware.RequireRole("admin"))
			clientMap.GET("", clientMapHandler.GetClientMap)
		}

		// The renewal book — what is due and when, across every instrument, with the client and the
		// admin behind each row. Read-only, and agency-scoped the same way the master lists are.
		renewals := v1.Group("/renewals")
		{
			renewals.Use(middleware.RequireAuth(cfg, userRepo))
			renewals.Use(middleware.RequireRole("admin"))
			renewals.GET("", renewalHandler.GetRenewals)
		}

		// Screen banners. Reading what belongs on your own screen is open to every signed-in role —
		// the audience is resolved from the caller's role, not from the request — while curating them
		// is platform-wide and therefore super_admin only.
		announcements := v1.Group("/announcements")
		{
			announcements.Use(middleware.RequireAuth(cfg, userRepo))

			announcements.GET("", announcementHandler.GetMine)

			superAdminAnnouncements := announcements.Group("")
			superAdminAnnouncements.Use(middleware.RequireRole(domain.RoleSuperAdmin))
			{
				superAdminAnnouncements.GET("/all", announcementHandler.GetAll)
				superAdminAnnouncements.POST("", announcementHandler.Create)
				superAdminAnnouncements.PUT("/:id", announcementHandler.Update)
				superAdminAnnouncements.DELETE("/:id", announcementHandler.Delete)
			}
		}

		// The approval queue between the catalog and the policy book. A client asks to be put on a
		// product; agency staff decide, and file the actual policy. Reading is open to every signed-in
		// role because the service scopes it — a client to their own requests, a plain admin to their
		// own agency — while deciding is staff-only and withdrawing is the client's own.
		policyRequests := v1.Group("/policy-requests")
		{
			policyRequests.Use(middleware.RequireAuth(cfg, userRepo))

			policyRequests.GET("", policyRequestHandler.List)
			policyRequests.GET("/counts", policyRequestHandler.GetCounts)
			policyRequests.POST("", policyRequestHandler.Submit)
			policyRequests.PUT("/:id/cancel", policyRequestHandler.Cancel)

			staffPolicyRequests := policyRequests.Group("")
			staffPolicyRequests.Use(middleware.RequireRole(domain.RoleAdmin, domain.RoleSuperAdmin))
			{
				staffPolicyRequests.PUT("/:id/approve", policyRequestHandler.Approve)
				staffPolicyRequests.PUT("/:id/reject", policyRequestHandler.Reject)
			}
		}

		// Admin Account Management routes (Super Admin only)
		admins := v1.Group("/admins")
		{
			// Public route — admin/super_admin login via AdminID + PIN (rate limited to prevent brute-force attacks)
			admins.POST("/login", middleware.RateLimit(15, time.Minute), userHandler.AdminLogin)

			// Protected routes (Require Login + super_admin role)
			protectedAdmins := admins.Group("")
			protectedAdmins.Use(middleware.RequireAuth(cfg, userRepo))
			protectedAdmins.Use(middleware.RequireRole("super_admin"))
			{
				protectedAdmins.POST("", userHandler.CreateAdmin)
				protectedAdmins.GET("", userHandler.GetAllAdmins)
				// Feeds the "generate" button on the create-admin form. A static segment beside
				// /:id/... routes, which Gin resolves in favour of the static one.
				protectedAdmins.GET("/next-id", userHandler.SuggestAdminID)
				protectedAdmins.DELETE("/:id", userHandler.DeleteAdmin)
				protectedAdmins.POST("/impersonate", userHandler.ImpersonateUser)
				protectedAdmins.GET("/expiring", userHandler.ListExpiringAdmins)
				protectedAdmins.PUT("/:id/expiry", userHandler.RenewAdminExpiry)
				protectedAdmins.POST("/:id/send-expiry-alert", userHandler.SendAdminExpiryAlert)
				protectedAdmins.POST("/merge-family", userHandler.MergeFamilyAccounts)
			}
		}

		// Access Request routes
		accessReqs := v1.Group("/access-requests")
		{
			// Public endpoint for clients to request access (rate limited to prevent form spam)
			accessReqs.POST("", middleware.RateLimit(10, time.Minute), accessReqHandler.SubmitRequest)

			// Admin-only endpoints for reviewing, approving & rejecting requests
			adminReqs := accessReqs.Group("")
			adminReqs.Use(middleware.RequireAuth(cfg, userRepo))
			adminReqs.Use(middleware.RequireRole("admin"))
			{
				adminReqs.GET("", accessReqHandler.GetAllRequests)
				adminReqs.GET("/:id", accessReqHandler.GetRequestByID)
				adminReqs.POST("/:id/approve", accessReqHandler.ApproveRequest)
				adminReqs.POST("/:id/reject", accessReqHandler.RejectRequest)
			}
		}

		// Advisor / admin applications.
		//
		// Kept apart from /access-requests in every way that matters: the queue is super-admin only,
		// and deciding an application creates nothing — no account, no Admin ID, no password, no PIN,
		// no credentials email. A super admin who takes an applicant on creates the account by hand
		// from Manage Admins. See AdminAccessRequestService for why staff access is never originated
		// by a public form, however well guarded the approval behind it is.
		adminAccessReqs := v1.Group("/admin-access-requests")
		{
			// Public, and held tighter than the client form: an agency takes on a handful of staff,
			// so there is no legitimate reason for this to be called often from one address.
			adminAccessReqs.POST("", middleware.RateLimit(5, time.Minute), adminAccessReqHandler.Submit)

			superAdminAccessReqs := adminAccessReqs.Group("")
			superAdminAccessReqs.Use(middleware.RequireAuth(cfg, userRepo))
			superAdminAccessReqs.Use(middleware.RequireRole(domain.RoleSuperAdmin))
			{
				superAdminAccessReqs.GET("", adminAccessReqHandler.List)
				superAdminAccessReqs.GET("/counts", adminAccessReqHandler.GetCounts)
				superAdminAccessReqs.GET("/:id", adminAccessReqHandler.GetByID)
				superAdminAccessReqs.PUT("/:id/review", adminAccessReqHandler.MarkReviewed)
				superAdminAccessReqs.PUT("/:id/reject", adminAccessReqHandler.Reject)
				superAdminAccessReqs.DELETE("/:id", adminAccessReqHandler.Delete)
			}
		}

		// Family Member routes
		familyMembers := v1.Group("/family-members")
		{
			familyMembers.Use(middleware.RequireAuth(cfg, userRepo))

			familyMembers.POST("", familyMemberHandler.AddMember)
			familyMembers.GET("", familyMemberHandler.GetMyMembers)
			familyMembers.GET("/:id", familyMemberHandler.GetByID)
			familyMembers.PUT("/:id", familyMemberHandler.UpdateMember)
			familyMembers.DELETE("/:id", familyMemberHandler.DeleteMember)

			// Admin route
			adminFamily := familyMembers.Group("")
			adminFamily.Use(middleware.RequireRole("admin"))
			{
				adminFamily.GET("/user/:userId", familyMemberHandler.GetMembersByUserIDAdmin)
			}
		}

		// General Insurance routes — clients may add policies from allowed Super Admin catalog
		// products and modify/delete only their own client-managed records; agency-managed
		// records and admin listing endpoints remain restricted to agency staff.
		generalInsurances := v1.Group("/general-insurances")
		{
			generalInsurances.Use(middleware.RequireAuth(cfg, userRepo))

			generalInsurances.POST("", generalInsuranceHandler.AddInsurance)
			generalInsurances.GET("", generalInsuranceHandler.GetMyInsurances)
			generalInsurances.GET("/:id", generalInsuranceHandler.GetByID)
			generalInsurances.PUT("/:id", generalInsuranceHandler.UpdateInsurance)
			generalInsurances.DELETE("/:id", generalInsuranceHandler.DeleteInsurance)

			adminInsurance := generalInsurances.Group("")
			adminInsurance.Use(middleware.RequireRole("admin"))
			{
				adminInsurance.GET("/all", generalInsuranceHandler.GetAllInsurancesAdmin)
				adminInsurance.GET("/user/:userId", generalInsuranceHandler.GetInsurancesByUserIDAdmin)
			}
		}

		// E-Vault Document routes
		documents := v1.Group("/documents")
		{
			documents.Use(middleware.RequireAuth(cfg, userRepo))

			documents.POST("", documentHandler.UploadDocument)
			documents.GET("", documentHandler.GetMyDocuments)
			documents.GET("/:id", documentHandler.GetByID)
			documents.PUT("/:id", documentHandler.UpdateDocument)
			documents.DELETE("/:id", documentHandler.DeleteDocument)

			// Admin route
			adminDocs := documents.Group("")
			adminDocs.Use(middleware.RequireRole("admin"))
			{
				adminDocs.GET("/user/:userId", documentHandler.GetDocumentsByUserIDAdmin)
			}
		}

		// Life Insurance routes — clients may add policies from allowed Super Admin catalog
		// products and modify/delete/mark-paid only their own client-managed records; agency-managed
		// records and admin listing endpoints remain restricted to agency staff.
		lifeInsurances := v1.Group("/life-insurances")
		{
			lifeInsurances.Use(middleware.RequireAuth(cfg, userRepo))

			lifeInsurances.POST("", lifeInsuranceHandler.CreatePolicy)
			lifeInsurances.GET("", lifeInsuranceHandler.GetPolicies)
			lifeInsurances.GET("/:id", lifeInsuranceHandler.GetByID)
			lifeInsurances.PUT("/:id", lifeInsuranceHandler.UpdatePolicy)
			lifeInsurances.DELETE("/:id", lifeInsuranceHandler.DeletePolicy)
			lifeInsurances.POST("/:id/mark-paid", lifeInsuranceHandler.MarkPremiumPaid)

			// Admin & Super Admin query routes
			adminLifeInsurance := lifeInsurances.Group("")
			adminLifeInsurance.Use(middleware.RequireRole("admin"))
			{
				adminLifeInsurance.GET("/user/:userId", lifeInsuranceHandler.GetPoliciesByUserIDAdmin)
			}
		}

		// Fixed Deposit / Postal routes — viewing is open to all authenticated users; modifications
		// (create/update/delete) are restricted to admin & super_admin.
		fixedDeposits := v1.Group("/fixed-deposits")
		{
			fixedDeposits.Use(middleware.RequireAuth(cfg, userRepo))

			fixedDeposits.GET("", fixedDepositHandler.GetFDs)
			fixedDeposits.GET("/:id", fixedDepositHandler.GetByID)

			// Admin & Super Admin write routes
			adminFixedDeposits := fixedDeposits.Group("")
			adminFixedDeposits.Use(middleware.RequireRole("admin"))
			{
				adminFixedDeposits.POST("", fixedDepositHandler.CreateFD)
				adminFixedDeposits.PUT("/:id", fixedDepositHandler.UpdateFD)
				adminFixedDeposits.DELETE("/:id", fixedDepositHandler.DeleteFD)
				adminFixedDeposits.GET("/user/:userId", fixedDepositHandler.GetFDsByUserIDAdmin)
			}
		}

		// Health Insurance routes — clients may add policies from allowed Super Admin catalog
		// products and modify/delete/mark-paid only their own client-managed records; agency-managed
		// records and admin listing endpoints remain restricted to agency staff.
		healthInsurances := v1.Group("/health-insurances")
		{
			healthInsurances.Use(middleware.RequireAuth(cfg, userRepo))

			healthInsurances.POST("", healthInsuranceHandler.CreatePolicy)
			healthInsurances.GET("", healthInsuranceHandler.GetPolicies)
			healthInsurances.GET("/:id", healthInsuranceHandler.GetByID)
			healthInsurances.PUT("/:id", healthInsuranceHandler.UpdatePolicy)
			healthInsurances.DELETE("/:id", healthInsuranceHandler.DeletePolicy)
			healthInsurances.POST("/:id/mark-paid", healthInsuranceHandler.MarkPremiumPaid)

			// Admin & Super Admin query routes
			adminHealthInsurance := healthInsurances.Group("")
			adminHealthInsurance.Use(middleware.RequireRole("admin"))
			{
				adminHealthInsurance.GET("/user/:userId", healthInsuranceHandler.GetPoliciesByUserIDAdmin)
			}
		}

		// Support Ticket routes — RBAC (client-owns-only vs admin-bypass, plus the
		// Status/AdminNotes client-field-stripping rule) is enforced inside the service layer.
		// DELETE is additionally restricted to super_admin at the router level.
		tickets := v1.Group("/tickets")
		{
			tickets.Use(middleware.RequireAuth(cfg, userRepo))

			tickets.POST("", supportTicketHandler.CreateTicket)
			tickets.GET("", supportTicketHandler.GetTickets)
			tickets.GET("/:id", supportTicketHandler.GetByID)
			tickets.PUT("/:id", supportTicketHandler.UpdateTicket)
			tickets.DELETE("/:id", middleware.RequireRole(domain.RoleSuperAdmin), supportTicketHandler.DeleteTicket)
		}

		// Product Catalog routes — fulfills the "KNOW ABOUT ALL PRODUCT" requirement. GET routes
		// are open to any authenticated role (client/advisor/admin/super_admin) — the service layer
		// forces client/advisor requesters to the published (is_active=true) subset, but lets a
		// plain admin view drafts too. Writes (create/update/delete) are Super Admin only — a plain
		// admin can view the full catalog but never modify it — gated at the router level, with the
		// service layer re-checking the role as defense in depth.
		products := v1.Group("/products")
		{
			products.Use(middleware.RequireAuth(cfg, userRepo))

			products.GET("", productHandler.GetProducts)
			products.GET("/:id", productHandler.GetByID)

			superAdminProducts := products.Group("")
			superAdminProducts.Use(middleware.RequireRole(domain.RoleSuperAdmin))
			{
				superAdminProducts.POST("", productHandler.CreateProduct)
				superAdminProducts.PUT("/:id", productHandler.UpdateProduct)
				superAdminProducts.DELETE("/:id", productHandler.DeleteProduct)
			}
		}

		// Dashboard routes — pure aggregation views over existing repositories, no own collection.
		dashboard := v1.Group("/dashboard")
		{
			dashboard.Use(middleware.RequireAuth(cfg, userRepo))

			clientDashboard := dashboard.Group("")
			clientDashboard.Use(middleware.RequireRole(domain.RoleClient, domain.RoleAdvisor))
			{
				clientDashboard.GET("/client", dashboardHandler.GetClientDashboard)
			}

			adminDashboard := dashboard.Group("")
			adminDashboard.Use(middleware.RequireRole("admin"))
			{
				adminDashboard.GET("/admin", dashboardHandler.GetAdminDashboard)
			}
		}

		// Report routes — pure orchestration over existing repositories, no own collection. RBAC
		// (client-self-only vs admin-can-target-any-client via ?user_id=) is enforced inside the
		// handler, so no RequireRole gate is needed at the router level; the route just requires
		// authentication.
		reports := v1.Group("/reports")
		{
			reports.Use(middleware.RequireAuth(cfg, userRepo))

			reports.GET("/portfolio", reportHandler.GetClientPortfolio)
		}

		// Agency Sync routes — automated bulk updates from LIC Premium Due List PDFs
		agency := v1.Group("/agency")
		{
			agency.Use(middleware.RequireAuth(cfg, userRepo))
			agency.Use(middleware.RequireRole("admin"))

			agency.POST("/sync/lic-due-list", agencySyncHandler.ProcessLICDueList)
			agency.POST("/sync/commission-report", agencySyncHandler.ProcessCommissionReport)
			agency.POST("/clients/:id/link-records", agencySyncHandler.LinkRecordsToClient)

			// Policy inbox — every row imported from a due list, and the action that attaches one
			// to a client account. Both roles reach these: an admin works their own book, a super
			// admin names the agency's book they are working on via `agency_id`.
			agency.GET("/imported-policies", agencySyncHandler.ListImportedPolicies)
			agency.POST("/imported-policies/:id/link", agencySyncHandler.LinkImportedPolicy)
			agency.DELETE("/imported-policies/:id", agencySyncHandler.DeleteImportedPolicy)

			// Deposit side of the same idea: a Post Office report fills the deposit inbox, and
			// linking a row creates the client's Fixed Deposit record.
			agency.POST("/sync/postal-report", agencySyncHandler.ProcessPostalReport)
			agency.GET("/imported-deposits", agencySyncHandler.ListImportedDeposits)
			agency.POST("/imported-deposits/:id/link", agencySyncHandler.LinkImportedDeposit)
			agency.DELETE("/imported-deposits/:id", agencySyncHandler.DeleteImportedDeposit)
		}

		// Financial Calculators routes — SIP, Lumpsum, and FD calculators with Admin rate settings
		calculators := v1.Group("/calculators")
		{
			calculators.Use(middleware.RequireAuth(cfg, userRepo))

			calculators.GET("/settings", calculatorHandler.GetSettings)
			// The default rates are one platform-wide setting shown to every agency's clients, so only a
			// super admin may change them — a plain admin editing them would rewrite other agencies' numbers.
			calculators.PUT("/settings", middleware.RequireRole(domain.RoleSuperAdmin), calculatorHandler.UpdateSettings)
			calculators.POST("/sip", calculatorHandler.CalculateSIP)
			calculators.POST("/lumpsum", calculatorHandler.CalculateLumpsum)
			calculators.POST("/fd", calculatorHandler.CalculateFD)
		}

		// Referral routes — agency staff share a referral code; every client who signs up with it is
		// attributed to them. Clients hold no referral code, so the whole group is staff-only:
		// an admin sees their own referrals, a super admin sees everyone's plus the leaderboard.
		referrals := v1.Group("/referrals")
		{
			referrals.Use(middleware.RequireAuth(cfg, userRepo))
			referrals.Use(middleware.RequireRole(domain.RoleAdmin))

			referrals.GET("/my-stats", referralHandler.GetMyStats)
			referrals.GET("/all", referralHandler.GetAllReferrals)
			referrals.GET("/summary", middleware.RequireRole(domain.RoleSuperAdmin), referralHandler.GetAdminSummary)
		}

		// Background maintenance (Cron) routes — pinged by external schedulers (UptimeRobot, cron-job.org)
		// Accepts secret via header (X-Cron-Secret / Bearer) or query param (?secret= or ?key=)
		cron := v1.Group("/cron")
		{
			cron.GET("/health", cronHandler.Health)
			cron.HEAD("/health", cronHandler.Health)
			cron.POST("/run", cronHandler.RunCron)
			cron.GET("/run", cronHandler.RunCron)
		}
	}

	return router
}
