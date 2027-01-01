FROM golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download && go mod verify
COPY main.go ./
COPY internal/ ./internal/
RUN CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="-s -w" -o /out/azathoth-api .

FROM alpine:3.23
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt
COPY --from=build --chmod=0555 /out/azathoth-api /usr/local/bin/azathoth-api
USER 65532:65532
WORKDIR /srv
EXPOSE 8080
HEALTHCHECK --interval=20s --timeout=4s --start-period=15s --retries=3 CMD ["wget","-q","-O","/dev/null","http://127.0.0.1:8080/healthz"]
ENTRYPOINT ["/usr/local/bin/azathoth-api"]
