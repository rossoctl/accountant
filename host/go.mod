module github.com/rossoctl/accountant/host

go 1.26.4

replace github.com/rossoctl/accountant => ../

require (
	github.com/rossoctl/accountant v0.18.1-0.20261203092703-3476c4c50a17
	github.com/tidwall/gjson v1.18.0
	github.com/tidwall/sjson v1.2.5
)

require (
	github.com/tidwall/match v1.1.1 // indirect
	github.com/tidwall/pretty v1.3.0 // indirect
)
