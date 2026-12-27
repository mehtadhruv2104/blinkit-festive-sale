module github.com/mehtadhruv2104/blinkit-festive-sale

go 1.27.5

replace golang.org/x/text => github.com/golang/text v0.29.0

replace golang.org/x/sync => github.com/golang/sync v0.17.0

replace golang.org/x/crypto => github.com/golang/crypto v0.42.0

replace go.uber.org/atomic => github.com/uber-go/atomic v1.11.0

replace golang.org/x/sys => github.com/golang/sys v0.36.0

replace gopkg.in/yaml.v3 => github.com/go-yaml/yaml v0.0.0-20220527083530-f6f7691b1fde

replace gopkg.in/check.v1 => github.com/go-check/check v0.0.0-20201130134442-10cb98267c6c

require (
	github.com/jackc/pgx/v5 v5.7.6
	github.com/redis/go-redis/v9 v9.14.0
)

require (
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/dgryski/go-rendezvous v0.0.0-20200823014737-9f7001d12a5f // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.2 // indirect
	golang.org/x/crypto v0.37.0 // indirect
	golang.org/x/sync v0.17.0 // indirect
	golang.org/x/text v0.29.0 // indirect
)
