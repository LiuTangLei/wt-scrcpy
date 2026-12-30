# Build from the root of an extracted Linux release for this architecture.
FROM scratch
COPY --chmod=0555 wt-scrcpy /wt-scrcpy
COPY LICENSE NOTICE modules.json /
COPY licenses/ /licenses/
USER 65532:65532
ENTRYPOINT ["/wt-scrcpy"]
