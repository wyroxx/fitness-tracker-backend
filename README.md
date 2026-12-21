# Fitness Tracker Backend

A Go REST API for logging workouts, tracking strength progress and getting
training suggestions. It uses Gin, GORM and PostgreSQL. Groq powers the optional
AI Coach and workout suggestions.

## Quick start

Install Docker with Compose and OpenSSL. From the repository root, run

```sh
./start.sh
```

On the first run, the script creates a local `.env` with two random JWT secrets
and starts PostgreSQL and the API. A new database comes with 6 muscle groups
and 60 exercises. No database dump or Go installation is required.

- [Health check](http://localhost:8080/healthz)
- [Swagger UI](http://localhost:8080/swagger/index.html)

Use `http://localhost:8080` in the iOS Simulator or `http://10.0.2.2:8080` in
the Android Emulator. Create an account in the app or via `POST /users`.
To test protected routes in Swagger, sign in with `POST /auth/login` and enter
`Bearer <access_token>` in **Authorize**.

For AI Coach and workout suggestions, set `GROQ_API_KEY` in `.env` and run
`./start.sh` again. The script keeps your existing settings.

Stop the services with `docker compose down`. The database stays in the Docker
volume. Existing databases skip initialization. Apply any missing SQL files
from [migrations](migrations/) in order when upgrading an older schema.

## Run the API with Go

With Go 1.24 or later and the `.env` created above, stop the API container
and run the server against the same PostgreSQL database.

```sh
docker compose stop api
set -a
. ./.env
set +a
go run .
```

## Project structure

- `main.go` and `http_server.go` configure the API and manage the HTTP server.
- `user/` handles registration, login and JWTs.
- `workout/` manages exercises, muscle groups, workouts and sets.
- `workout/profile/` calculates weekly summaries, muscle balance and estimated 1RM, and runs AI Coach jobs.
- `llm/` sends requests to Groq.
- `shared/` contains authentication and error middleware.
- `docker/init/` sets up a new database and loads the exercise catalog.
- `migrations/` contains PostgreSQL schema updates.
- `docs/` contains the Swagger specification and [profile response examples](docs/profile-examples.json).
- `cmd/profile-fixture/` creates a demo account with six weeks of workouts.
