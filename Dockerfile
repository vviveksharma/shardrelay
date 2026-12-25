# ---- build stage ----
FROM golang:1.27-alpine AS build

WORKDIR /src

# Cache module downloads separately from source changes.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

# ---- runtime stage ----
FROM alpine:3.22

RUN apk add --no-cache poppler-utils \
  && addgroup -S app && adduser -S -G app -u 10001 app

COPY --from=build /out/server /usr/local/bin/server
COPY .env .

USER app
EXPOSE 8080

ENTRYPOINT ["server"]
