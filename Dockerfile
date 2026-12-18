FROM scratch
ARG HUB_ARCH
COPY --chmod=0555 notify-linux-${HUB_ARCH} /notify
USER 10001:10001
ENTRYPOINT ["/notify"]
