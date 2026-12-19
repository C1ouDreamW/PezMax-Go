module github.com/PezMax/PezMax-Go/PezMax-Agent

go 1.22.10

// The storage port keeps the GoAdmin db adapter only as a compatibility seam.
// An independent assistant deployment owns its own database and data volume;
// this does not import or migrate the production application's business tables.
require github.com/GoAdminGroup/go-admin v0.0.0

// Indirect requirements are inherited from the existing local GoAdmin module
// used only for its PostgreSQL db/config connection seam.
require (
	github.com/NebulousLabs/fastrand v0.0.0-20181203155948-6fb6489aac4e // indirect
	github.com/golang/snappy v0.0.4 // indirect
	github.com/lib/pq v1.10.5 // indirect
	github.com/syndtr/goleveldb v1.0.0 // indirect
	go.uber.org/atomic v1.9.0 // indirect
	go.uber.org/multierr v1.7.0 // indirect
	go.uber.org/zap v1.19.1 // indirect
	golang.org/x/crypto v0.32.0 // indirect
	golang.org/x/sys v0.29.0 // indirect
	gopkg.in/ini.v1 v1.67.0 // indirect
	gopkg.in/natefinch/lumberjack.v2 v2.2.1 // indirect
	gopkg.in/yaml.v2 v2.4.0 // indirect
	xorm.io/builder v0.3.7 // indirect
	xorm.io/xorm v1.0.2 // indirect
)

replace github.com/GoAdminGroup/go-admin => ../k_admin
