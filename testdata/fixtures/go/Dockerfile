FROM golang:1.22

ENV CGO_ENABLED=0
WORKDIR /src
COPY . .
RUN go build -trimpath -o /bin/api ./cmd/api

EXPOSE 8080
ENTRYPOINT ["/bin/api"]
