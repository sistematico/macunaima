FROM docker.io/library/golang:1.25-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY *.go ./
COPY dashboard/ dashboard/
COPY moderation/nudity.py moderation/
COPY assets/macunaima-640x360.jpg assets/
RUN CGO_ENABLED=0 go build -trimpath -o /macunaima .

FROM docker.io/library/python:3.12-slim-bookworm
RUN apt-get update \
    && apt-get install -y --no-install-recommends ffmpeg \
    && rm -rf /var/lib/apt/lists/*
COPY moderation/requirements.txt /opt/macunaima/requirements.txt
RUN pip install --no-cache-dir -r /opt/macunaima/requirements.txt
COPY --from=build /macunaima /macunaima
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/macunaima"]
