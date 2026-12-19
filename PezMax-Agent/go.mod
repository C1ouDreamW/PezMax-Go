module github.com/PezMax/PezMax-Go/PezMax-Agent

go 1.22

// The storage port keeps the GoAdmin db adapter only as a compatibility seam.
// An independent assistant deployment owns its own database and data volume;
// this does not import or migrate the production application's business tables.
require (
	github.com/GoAdminGroup/go-admin v0.0.0
	github.com/gin-gonic/gin v1.10.0
	github.com/google/uuid v1.6.0
)

replace github.com/GoAdminGroup/go-admin => ../k_admin
