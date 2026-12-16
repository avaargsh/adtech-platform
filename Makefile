.PHONY: demo-up demo-seed demo-run demo-test demo-down
# Export an explicit COMPOSE_PROJECT_NAME in the operator shell first.
demo-up demo-seed demo-run demo-test demo-down:
	python3 ops/preview/demo_delivery.py $(patsubst demo-%,%,$@)
