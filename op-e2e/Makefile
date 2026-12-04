# nproc is for linux, sysctl for Mac and then fallback to 4 if neither is available
num_cores := $(shell nproc 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null || echo 4)

# Generally, JUNIT_FILE is set in CI but may be specified to an arbitrary file location to emulate CI locally
# If JUNIT_FILE is set, JSON_LOG_FILE should also be set
ifdef JUNIT_FILE
	go_test = OP_TESTLOG_DISABLE_COLOR=true OP_E2E_DISABLE_PARALLEL=false gotestsum --format=testname --junitfile=$(JUNIT_FILE) --jsonfile=$(JSON_LOG_FILE) -- -failfast
  # Note: -parallel must be set to match the number of cores in the resource class
	go_test_flags = -timeout=60m -parallel=$(num_cores)
else
	go_test = go test
	go_test_flags = -v
endif

test: test-ws
.PHONY: test

test-external-%:
	make -C ./external_$*/
	$(go_test) $(go_test_flags) --externalL2 ./external_$*/

test-ws:
	$(go_test) $(go_test_flags) ./system/... ./e2eutils/... ./opgeth/... ./interop/...
.PHONY: test-ws

test-actions:
	$(go_test) $(go_test_flags) ./actions/...
.PHONY: test-actions

test-http:
	OP_E2E_USE_HTTP=true $(go_test) $(go_test_flags) ./system/... ./e2eutils/... ./opgeth/... ./interop/...
.PHONY: test-http

clean:
	rm -r ../.devnet
.PHONY: clean

fuzz:
	parallel --tag -N1 "go test -run NOTAREALTEST -tags cgo_test -v -fuzztime 10s -fuzz {} ./opgeth" ::: FuzzFjordCostFunction FuzzFastLzGethSolidity FuzzFastLzCgo

ifndef CONTRACT
gen-binding:
	$(error CONTRACT is required, usage: make gen-binding CONTRACT=OPContractsManager)
else
gen-binding:
	cd ../packages/contracts-bedrock && just build
	./scripts/gen-binding.sh $(CONTRACT)
endif
.PHONY: gen-binding

gen-mantle-binding:
	cd ../packages/contracts-bedrock && just build
	./scripts/gen-mantle-binding.sh $(CONTRACT)
.PHONY: gen-mantle-binding
