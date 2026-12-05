FROM docker.io/library/golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY main.go dashboard.go dashboard_store.go ./
COPY dashboard/ dashboard/
COPY assets/macunaima-640x360.jpg assets/
RUN CGO_ENABLED=0 go build -trimpath -o /macunaima .

FROM scratch
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /macunaima /macunaima
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/macunaima"]
