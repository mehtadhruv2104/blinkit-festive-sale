FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/ ./cmd/...

FROM alpine:3.22
RUN adduser -D -u 10001 app && mkdir /logs && chown app /logs
COPY --from=build /out/ /bin/
COPY deploy/start.sh /bin/start.sh
USER app
CMD ["/bin/start.sh"]
