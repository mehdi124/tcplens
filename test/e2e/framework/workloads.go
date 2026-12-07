package framework

import (
	"context"
	"strings"
)

// WorkloadNamespace holds the traffic generators.
const WorkloadNamespace = "e2e"

// Workload names, as the agent labels them.
const (
	ServerWorkload = "server"
	ClientWorkload = "client"
	// ClosedService selects the server pods on a port where nothing listens.
	ClosedService = "closed"
)

// Ports of the server.
const (
	BulkPort   = "8080"
	ResetPort  = "8081"
	ClosedPort = "80"
)

// workloadsManifest runs one server and one client Deployment (see test/e2e/workload).
const workloadsManifest = `
apiVersion: v1
kind: Namespace
metadata:
  name: e2e
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: server
  namespace: e2e
spec:
  replicas: 1
  selector:
    matchLabels: {app: server}
  template:
    metadata:
      labels: {app: server, e2e: tcplens}
    spec:
      terminationGracePeriodSeconds: 1
      containers:
        - name: server
          image: WORKLOAD_IMAGE
          imagePullPolicy: Never
          args: [serve]
          ports:
            - containerPort: 8080
            - containerPort: 8081
---
apiVersion: v1
kind: Service
metadata:
  name: server
  namespace: e2e
spec:
  selector: {app: server}
  ports:
    - {name: bulk, port: 8080}
    - {name: reset, port: 8081}
---
apiVersion: v1
kind: Service
metadata:
  name: closed
  namespace: e2e
spec:
  selector: {app: server}
  ports:
    - {name: closed, port: 80, targetPort: 9}
---
apiVersion: apps/v1
kind: Deployment
metadata:
  name: client
  namespace: e2e
spec:
  replicas: 1
  selector:
    matchLabels: {app: client}
  template:
    metadata:
      labels: {app: client, e2e: tcplens}
    spec:
      terminationGracePeriodSeconds: 1
      containers:
        - name: client
          image: WORKLOAD_IMAGE
          imagePullPolicy: Never
          args: [client, --server=server, --closed=closed:80]
`

// DeployWorkloads starts the server and client and waits until both run.
func (c *Cluster) DeployWorkloads(ctx context.Context) error {
	if err := c.Apply(ctx, strings.ReplaceAll(workloadsManifest, "WORKLOAD_IMAGE", c.WorkloadImage)); err != nil {
		return err
	}
	for _, d := range []string{ServerWorkload, ClientWorkload} {
		if err := c.Run(ctx, "kubectl", "-n", WorkloadNamespace, "rollout", "status", "deployment/"+d, "--timeout=2m"); err != nil {
			return err
		}
	}
	return nil
}
