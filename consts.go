package main

const (
	MINECRAFT_PORT = 25565
	RCON_PORT      = 25575
	RCON_PASSWORD  = "pass"
	HTTP_PORT      = 8080
	SSH_PORT       = 2222
)

type Role string

const (
	RoleAdmin  Role = "admin"
	RolePlayer Role = "player"
)
