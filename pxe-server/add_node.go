package main

import (
	"database/sql"
	"fmt"
	"log"
	"os"

	_ "github.com/mattn/go-sqlite3"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Println("Usage: go run add_node.go <database_path> <hostname> <mac_address> <ip_address> <ssh_key> <k8s_role>")
		fmt.Println("Example: go run add_node.go nodes.db node1 52:54:00:12:34:56 10.0.0.51/24 'ssh-rsa AAAA...' server")
		os.Exit(1)
	}

	if len(os.Args) != 8 {
		log.Fatal("All arguments are required")
	}

	dbPath := os.Args[1]
	hostname := os.Args[2]
	macAddress := os.Args[3]
	ipAddress := os.Args[4]
	sshKey := os.Args[5]
	k8sRole := os.Args[6]
	initialNode := os.Args[7]

	db, err := sql.Open("sqlite3", dbPath)
	if err != nil {
		log.Fatalf("Failed to open database: %v", err)
	}
	defer db.Close()

	// Create table if not exists
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS nodes (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			hostname TEXT NOT NULL,
			mac_address TEXT NOT NULL UNIQUE,
			ip_address TEXT NOT NULL,
			ssh_key TEXT NOT NULL,
			k8s_role TEXT NOT NULL,
			initial_node BOOLEAN NOT NULL DEFAULT 0
		)
	`)
	if err != nil {
		log.Fatalf("Failed to create table: %v", err)
	}

	isInitialNode := false
	if initialNode == "true" {
		isInitialNode = true
	}
	// Insert node
	_, err = db.Exec(
		"INSERT INTO nodes (hostname, mac_address, ip_address, ssh_key, k8s_role, initial_node) VALUES (?, ?, ?, ?, ?, ?)",
		hostname, macAddress, ipAddress, sshKey, k8sRole, isInitialNode,
	)
	if err != nil {
		log.Fatalf("Failed to insert node: %v", err)
	}

	fmt.Printf("Successfully added node: %s (%s)\n", hostname, macAddress)
}
