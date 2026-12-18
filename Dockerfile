# syntax=docker/dockerfile:1
FROM docker.io/library/alpine:3.25.0@sha256:69447917796609cfd4bc55d0e4989e311549510ca3c5ee4eb768e25dce5f78bc

ARG TARGETPLATFORM

COPY ${TARGETPLATFORM}/ibdm /usr/local/bin/

USER 1000:1000

ENTRYPOINT ["/usr/local/bin/ibdm"]
