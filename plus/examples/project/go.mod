module github.com/otfabric/go-s7comm/plus/examples/project

go 1.26

// A program to read and copy, never released: it is built against the two modules beside it.
replace (
	github.com/otfabric/go-s7comm => ../../..
	github.com/otfabric/go-s7comm/plus => ../..
)

require (
	github.com/otfabric/go-s7comm v0.0.0-00010101000000-000000000000
	github.com/otfabric/go-s7comm/plus v0.0.0-00010101000000-000000000000
)

require (
	github.com/otfabric/go-cotp v1.4.4 // indirect
	github.com/otfabric/go-tpkt v1.2.2 // indirect
)
