module github.com/rossoctl/accountant/host

go 1.26.4

replace github.com/rossoctl/accountant => ../

require (
	github.com/rossoctl/accountant v0.22.1-0.20261220135043-dc4402f87ecf
	github.com/tidwall/gjson v1.18.0
	github.com/tidwall/sjson v1.2.5
)

require (
	github.com/tidwall/match v1.1.1 // indirect
	github.com/tidwall/pretty v1.3.0 // indirect
)
