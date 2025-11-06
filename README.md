# homelab

Various tooling to manage my homelab. WIP as I rebuild the lab to run k8s.

Eventually this will also be running "production", i.e. my self-hosted infra.

## pxe-server

The bootstrapper.

This has a small database of nodes for the cluster, and serves iPXE scripts for
the nodes to boot Flatcar Linux. It also serves Ignition config which will
install k3s and either initialize or join a cluster.

It also serves as a proxy for the Kubernetes control plane, proxying any
requests not beginning with `/_ipxe/` to healthy nodes in the cluster.
This enables the cluster to use a domain name (pointed at this service)
to load-balance requests and provide a stable endpoint for all nodes.

Details in `pxe-server/README.md`.
