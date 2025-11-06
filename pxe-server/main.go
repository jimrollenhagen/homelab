package main

import (
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/mattn/go-sqlite3"
	"gopkg.in/yaml.v3"
)

type Config struct {
	ClusterDomain  string `yaml:"cluster_domain"`
	ClusterToken   string `yaml:"cluster_token"`
	KernelPath     string `yaml:"kernel_path"`
	InitrdPath     string `yaml:"initrd_path"`
	ServerAddress  string `yaml:"server_address"`
	DatabasePath   string `yaml:"database_path"`
}

type ProxyBackend struct {
	Hostname  string
	IPAddress string
	Healthy     bool
}

type Node struct {
	ID          int
	Hostname    string
	MacAddress  string
	IPAddress   string
	SSHKey      string
	K8sRole     string
	InitialNode bool
}

type Server struct {
	config      Config
	db          *sql.DB
	healthyNodes []ProxyBackend
	currentIdx   int
	mu           sync.RWMutex
}

func main() {
	configPath := "config.yaml"
	if len(os.Args) > 1 {
		configPath = os.Args[1]
	}

	server, err := NewServer(configPath)
	if err != nil {
		log.Fatalf("Failed to create server: %v", err)
	}
	defer server.db.Close()

	// Start health check routine
	go server.healthCheckLoop()

	// Setup HTTP routes
	mux := http.NewServeMux()
	
	// PXE boot endpoints
	mux.HandleFunc("/_ipxe/boot.ipxe", server.handleBootIPXE)
	mux.HandleFunc("/_ipxe/", server.handleIPXERoutes)
	
	// Default handler for load balancing
	mux.HandleFunc("/", server.handleLoadBalance)

	//addr := server.config.ServerAddress
	addr := "0.0.0.0:8081"
	log.Printf("Starting server on %s", addr)
	if err := http.ListenAndServe(addr, mux); err != nil {
		log.Fatalf("Server failed: %v", err)
	}
}

func NewServer(configPath string) (*Server, error) {
	// Load config
	configData, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read config: %w", err)
	}

	var config Config
	if err := yaml.Unmarshal(configData, &config); err != nil {
		return nil, fmt.Errorf("failed to parse config: %w", err)
	}

	// Open database
	db, err := sql.Open("sqlite3", config.DatabasePath)
	if err != nil {
		return nil, fmt.Errorf("failed to open database: %w", err)
	}

	// Create table if not exists
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS nodes (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			hostname TEXT NOT NULL,
			mac_address TEXT NOT NULL UNIQUE,
			ip_address TEXT NOT NULL,
			ssh_key TEXT NOT NULL,
			k8s_role TEXT NOT NULL
		)
	`)
	if err != nil {
		return nil, fmt.Errorf("failed to create table: %w", err)
	}

	server := &Server{
		config:       config,
		db:           db,
		healthyNodes: []ProxyBackend{},
		currentIdx:   0,
	}

	return server, nil
}

func (s *Server) healthCheckLoop() {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()

	// Do initial health check
	s.performHealthCheck()

	for range ticker.C {
		s.performHealthCheck()
	}
}

func (s *Server) performHealthCheck() {
	// TODO(jroll) only select relevant columns
	rows, err := s.db.Query("SELECT hostname, ip_address FROM nodes WHERE k8s_role = 'server'")
	if err != nil {
		log.Printf("Failed to query nodes: %v", err)
		return
	}
	defer rows.Close()

	var nodes []ProxyBackend
	for rows.Next() {
		var node ProxyBackend
		if err := rows.Scan(&node.Hostname, &node.IPAddress); err != nil {
			log.Printf("Failed to scan node: %v", err)
			continue
		}

		// Extract IP without CIDR notation
		ip := strings.Split(node.IPAddress, "/")[0]
		
		// TCP health check on port 6443
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("%s:6443", ip), 2*time.Second)
		if err != nil {
			node.Healthy = false
			log.Printf("Node %s (%s) is unhealthy: %v", node.Hostname, ip, err)
		} else {
			conn.Close()
			node.Healthy = true
			log.Printf("Node %s (%s) is healthy", node.Hostname, ip)
		}

		nodes = append(nodes, node)
	}

	// Update healthy nodes list
	s.mu.Lock()
	s.healthyNodes = []ProxyBackend{}
	for _, node := range nodes {
		if node.Healthy {
			s.healthyNodes = append(s.healthyNodes, node)
		}
	}
	s.mu.Unlock()

	log.Printf("Health check complete: %d/%d nodes healthy", len(s.healthyNodes), len(nodes))
}

func (s *Server) handleBootIPXE(w http.ResponseWriter, r *http.Request) {
	kernelFilename := filepath.Base(s.config.KernelPath)
	initrdFilename := filepath.Base(s.config.InitrdPath)

	script := fmt.Sprintf(`#!ipxe

# this is the IP/port our server is accessible at, from the config file
set base-url http://%s/_ipxe/image
set ignition-url http://%s/_ipxe
set ignition ${mac}.ign

kernel ${base-url}/%s initrd=%s flatcar.first_boot=1 ignition.config.url=${ignition-url}/${ignition}
initrd ${base-url}/%s
boot
`, s.config.ServerAddress, s.config.ServerAddress, kernelFilename, initrdFilename, initrdFilename)

	w.Header().Set("Content-Type", "text/plain")
	w.Write([]byte(script))
}

func (s *Server) handleIPXERoutes(w http.ResponseWriter, r *http.Request) {
	log.Printf("got request at: %s", r.URL.Path)
	path := strings.TrimPrefix(r.URL.Path, "/_ipxe/")

	// Handle image serving
	if strings.HasPrefix(path, "image/") {
		filename := strings.TrimPrefix(path, "image/")
		s.handleImageServe(w, r, filename)
		return
	}

	// Handle ignition files
	if strings.HasSuffix(path, ".ign") {
		macAddress := strings.TrimSuffix(path, ".ign")
		s.handleIgnitionFile(w, r, macAddress)
		return
	}

	http.NotFound(w, r)
}

func (s *Server) handleImageServe(w http.ResponseWriter, r *http.Request, filename string) {
	var path string
	
	kernelFilename := filepath.Base(s.config.KernelPath)
	initrdFilename := filepath.Base(s.config.InitrdPath)

	if filename == kernelFilename {
		path = s.config.KernelPath
	} else if filename == initrdFilename {
		path = s.config.InitrdPath
	} else {
		http.NotFound(w, r)
		return
	}

	log.Printf("opening image: %s", filename)
	file, err := os.Open(path)
	if err != nil {
		http.Error(w, "Image not found", http.StatusNotFound)
		return
	}
	defer file.Close()

	fi, err := os.Stat(path)
	if err != nil {
		http.Error(w, "Image not found", http.StatusNotFound)
		return
	}

	if fi.Size() >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(fi.Size(), 10))
	} else {
		log.Printf("Unknown file size for image")
	}
	w.Header().Set("Content-Type", "application/octet-stream")

	log.Printf("started streaming image: %s", filename)
	io.Copy(w, file)
	log.Printf("completed image request: %s", filename)
}

func (s *Server) handleIgnitionFile(w http.ResponseWriter, r *http.Request, macAddress string) {
	var node Node
	// Try to find by MAC address with various formats
	err := s.db.QueryRow("SELECT hostname, mac_address, ip_address, ssh_key, k8s_role, initial_node FROM nodes WHERE LOWER(mac_address) = ?", macAddress).
		Scan(&node.Hostname, &node.MacAddress, &node.IPAddress, &node.SSHKey, &node.K8sRole, &node.InitialNode)
	
	if err != nil {
		log.Printf("Node not found for MAC %s: %v", macAddress, err)
		http.Error(w, "Node not found", http.StatusNotFound)
		return
	}

	// Generate the network config
	// TODO(jroll) handle other subnets
	networkConfig := fmt.Sprintf(`[Match]
MACAddress=%s

[Network]
Address=%s
Gateway=10.0.0.1
DNS=10.0.0.1
`, node.MacAddress, node.IPAddress)

	networkConfigBase64 := base64.StdEncoding.EncodeToString([]byte(networkConfig))

	// Determine K3S_EXEC based on role
	k3sExec := ""
	if node.K8sRole == "server" {
		if node.InitialNode {
			k3sExec = "server --cluster-init"
		} else {
			k3sExec = fmt.Sprintf("server --server https://%s:6443", s.config.ClusterDomain)
		}
	} else {
		k3sExec = fmt.Sprintf("agent --server https://%s:6443", s.config.ClusterDomain)
	}

	// Generate systemd unit for k3s installation
	k3sUnit := fmt.Sprintf(`[Unit]
Description=Run K3s script
Wants=network-online.target
After=network.target network-online.target        
ConditionPathExists=/opt/k3s-install.sh
ConditionPathExists=!/opt/bin/k3s
[Service]
Type=forking
TimeoutStartSec=180
RemainAfterExit=yes
KillMode=process
Environment="K3S_TOKEN=%s"
Environment="INSTALL_K3S_EXEC=%s"
ExecStart=/usr/bin/sh -c "/opt/k3s-install.sh"
[Install]
WantedBy=multi-user.target
`, s.config.ClusterToken, k3sExec)

	ignition := map[string]interface{}{
		"ignition": map[string]interface{}{
			"version": "3.4.0",
		},
		"passwd": map[string]interface{}{
			"users": []map[string]interface{}{
				{
					"name": "core",
					"sshAuthorizedKeys": []string{
						node.SSHKey,
					},
				},
			},
		},
		"storage": map[string]interface{}{
			"files": []map[string]interface{}{
				{
					"path": "/etc/hostname",
					"contents": map[string]interface{}{
						"compression": "",
						"source":      fmt.Sprintf("data:,%s.%s", node.Hostname, s.config.ClusterDomain),
					},
				},
				{
					"path": "/etc/systemd/network/10-ens2.network",
					"contents": map[string]interface{}{
						"compression": "",
						"source":      fmt.Sprintf("data:;base64,%s", networkConfigBase64),
					},
				},
				{
					"path": "/opt/k3s-install.sh",
					"contents": map[string]interface{}{
						"source": "https://get.k3s.io/",
					},
					"mode": 493,
				},
			},
		},
		"systemd": map[string]interface{}{
			"units": []map[string]interface{}{
				{
					"contents": k3sUnit,
					"enabled":  true,
					"name":     "k3s-install.service",
				},
			},
		},
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(ignition)
}

func (s *Server) handleLoadBalance(w http.ResponseWriter, r *http.Request) {
	s.mu.RLock()
	healthyCount := len(s.healthyNodes)
	s.mu.RUnlock()

	if healthyCount == 0 {
		http.Error(w, "No healthy backend nodes available", http.StatusServiceUnavailable)
		return
	}

	// Round-robin selection
	s.mu.Lock()
	node := s.healthyNodes[s.currentIdx%healthyCount]
	s.currentIdx++
	s.mu.Unlock()

	// Extract IP without CIDR notation
	ip := strings.Split(node.IPAddress, "/")[0]
	
	// Create reverse proxy to the selected node
	target := &url.URL{
		Scheme: "https",
		Host:   fmt.Sprintf("%s:6443", ip),
	}

	proxy := httputil.NewSingleHostReverseProxy(target)
	
	// Modify the request
	originalDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		originalDirector(req)
		req.Host = target.Host
	}

	// Handle TLS (skip verification for internal cluster communication)
	// TODO(jroll) can we use IP as SAN instead, or do we need the k8s CA to do that?
	// maybe make it optional if we put the CA on the node record
	proxy.Transport = &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
	}

	proxy.ServeHTTP(w, r)
}
