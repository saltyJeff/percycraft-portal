package main

const (
	MINECRAFT_PORT = 25565
	HTTP_PORT      = 8080
)

type Role string

const (
	RoleAdmin  Role = "admin"
	RolePlayer Role = "player"
)
