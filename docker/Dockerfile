# The Docker image of a Trustabl Discover release. It wraps the release's own
# Linux programs, so the image and the archives hold the same files.
# scripts/build-image.sh lays out the folder this file is built from.

# The Trustabl Analyzer, which lists the agents in a repo.
FROM ghcr.io/trustabl/agent-reliability-analyzer:0.1.20@sha256:ef68d9d72ef066341245df09791864f414dbf9821c8be2ae0949483f17f30607 AS analyzer

# Its signed detection rules. They are pulled once, on the machine that builds,
# so every platform holds the same ones.
FROM --platform=$BUILDPLATFORM ghcr.io/trustabl/agent-reliability-analyzer:0.1.20@sha256:ef68d9d72ef066341245df09791864f414dbf9821c8be2ae0949483f17f30607 AS rules
ENV HOME=/tmp TRUSTABL_TELEMETRY=disabled
RUN ["/usr/local/bin/trustabl", "rules", "pull", "--rules-source", "production"]

FROM alpine:3.25.1@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e
# Discover reads repos with git. The upgrade takes the fixes Alpine published
# after this base image.
RUN apk upgrade --no-cache && apk add --no-cache git
COPY --from=analyzer /usr/local/bin/trustabl /usr/local/bin/trustabl
COPY --from=rules /tmp/.cache/trustabl/bundles /usr/share/trustabl/bundles
COPY --chmod=0755 docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh
ARG TARGETPLATFORM
COPY --chmod=0755 $TARGETPLATFORM/trustabl-discover /usr/local/bin/trustabl-discover
# With this file here, the program reads AWS with an IAM role only and takes no
# access key (cli/image.go). It is root's, so the image's user cannot remove it.
COPY --chmod=0444 aws-roles-only /usr/local/bin/trustabl-discover.aws-roles-only
COPY $TARGETPLATFORM/LICENSE $TARGETPLATFORM/NOTICE $TARGETPLATFORM/THIRD_PARTY_NOTICES.md /usr/share/doc/trustabl-discover/
# Any user id can run the image: everyone can read the rules, and the home and
# work folders are shared the way /tmp is.
RUN chmod -R a+rX /usr/share/trustabl && install -d -m 1777 /state /work

ENV HOME=/state TRUSTABL_TELEMETRY=disabled
WORKDIR /work
USER 65532:65532
ENTRYPOINT ["docker-entrypoint.sh"]

ARG VERSION
ARG REVISION
LABEL org.opencontainers.image.title="Trustabl Discover" \
      org.opencontainers.image.description="Finds the shadow AI agents your company runs, in its code and connected services, and scores their risk." \
      org.opencontainers.image.source="https://github.com/trustabl/shadow-ai" \
      org.opencontainers.image.documentation="https://github.com/trustabl/shadow-ai/blob/main/docs/docker.md" \
      org.opencontainers.image.vendor="Trustabl" \
      org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.version="$VERSION" \
      org.opencontainers.image.revision="$REVISION"
