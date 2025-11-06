# PXE Boot and K3s Load Balancer Server

This Go server manages PXE booting for Flatcar Linux nodes and load balances requests to Kubernetes API server instances.

## Features

- SQLite database for node management
- PXE boot script generation (iPXE)
- Ignition file generation for Flatcar Linux provisioning
- Automatic health checking of K3s nodes (every 10s)
- Round-robin load balancing to healthy K3s API servers
- Serves kernel and initrd images for network boot

## Setup

### 1. Install Dependencies

```bash
go mod download
```

### 2. Configure the Server

Copy the example configuration:

```bash
cp config.yaml.example config.yaml
```

Edit `config.yaml` with your settings:

```yaml
cluster_domain: "k3s.local"
cluster_token: "your-secret-token-here"
kernel_path: "/path/to/flatcar_production_pxe.vmlinuz"
initrd_path: "/path/to/flatcar_production_pxe_image.cpio.gz"
server_address: "10.0.0.100:8080"
database_path: "nodes.db"
```

### 3. Download Flatcar Images

Download the Flatcar Linux PXE images:

```bash
wget https://stable.release.flatcar-linux.net/amd64-usr/current/flatcar_production_pxe.vmlinuz
wget https://stable.release.flatcar-linux.net/amd64-usr/current/flatcar_production_pxe_image.cpio.gz
```

Update the paths in `config.yaml` to point to these files.

### 4. Add Nodes to Database

Use the helper script to add nodes:

```bash
go run add_node.go nodes.db node1 52:54:00:12:34:56 10.0.0.51/24 "ssh-rsa AAAAB3NzaC1..." server true
go run add_node.go nodes.db node2 52:54:00:12:34:57 10.0.0.52/24 "ssh-rsa AAAAB3NzaC1..." server false
go run add_node.go nodes.db node3 52:54:00:12:34:58 10.0.0.53/24 "ssh-rsa AAAAB3NzaC1..." agent false
```

Parameters:
- `hostname`: Node hostname
- `mac_address`: MAC address (any format with colons or dashes)
- `ip_address`: IP address with CIDR notation (e.g., 10.0.0.51/24)
- `ssh_key`: SSH public key for the core user
- `k8s_role`: Either "server" or "agent"
- `initial_node`: "true" if this is the initial node in the cluster, false otherwise

### 5. Build and Run

```bash
go build -o pxe-server
./pxe-server
```

Or run directly:

```bash
go run main.go
```

## API Endpoints

### PXE Boot Endpoints

- `GET /_ipxe/boot.ipxe` - iPXE boot script
- `GET /_ipxe/{mac_address}.ign` - Ignition file for specific MAC address
- `GET /_ipxe/image/{filename}` - Serves kernel/initrd images

### Load Balancer

- `GET /*` - All other requests are load balanced to healthy K3s API servers on port 6443

## How It Works

### PXE Boot Process

1. A node boots via PXE and requests the boot script from `/_ipxe/boot.ipxe`
2. The boot script tells the node to:
   - Download the kernel and initrd from `/_ipxe/image/`
   - Download its Ignition config from `/_ipxe/{mac}.ign`
3. The Ignition file configures:
   - Hostname and network settings
   - SSH keys
   - K3s installation and startup

### Health Checking

- Every 10 seconds, the server checks all nodes with `k8s_role="server"`
- TCP connection test to port 6443 (K3s API server)
- Only healthy nodes receive load-balanced traffic

### Load Balancing

- Round-robin distribution across healthy nodes
- Requests to non-`/_ipxe/` paths are proxied to K3s API servers
- Automatic failover when nodes become unhealthy

## Database Schema

```sql
CREATE TABLE nodes (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    hostname TEXT NOT NULL,
    mac_address TEXT NOT NULL UNIQUE,
    ip_address TEXT NOT NULL,
    ssh_key TEXT NOT NULL,
    k8s_role TEXT NOT NULL,
    initial_node BOOLEAN NOT NULL DEFAULT 0
);
```

## Network Configuration

The generated Ignition file configures the network interface `ens2`. If your nodes use a different interface name, you'll need to modify the code at line 249 in `main.go`:

```go
"path": "/etc/systemd/network/10-ens2.network",
```

Change `10-ens2.network` to match your interface (e.g., `10-eth0.network`, `10-eno1.network`).

## Troubleshooting

### Nodes not booting

- Verify the kernel and initrd paths in config.yaml
- Check that the PXE server is accessible from the network
- Ensure DHCP is configured to point to this server for PXE boot

### Health checks failing

- Verify nodes can reach each other on port 6443
- Check firewall rules
- Ensure K3s is actually running on the nodes

### Load balancing not working

- Check that at least one node has `k8s_role="server"` and is healthy
- Verify the node IPs are correct in the database
- Check server logs for health check results

## License

MIT
