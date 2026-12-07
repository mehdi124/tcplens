# Traffic generator for the end-to-end tests. Build the static binary first:
#   CGO_ENABLED=0 GOOS=linux go build -o test/e2e/workload/workload ./test/e2e/workload
FROM scratch
COPY workload /workload
ENTRYPOINT ["/workload"]
