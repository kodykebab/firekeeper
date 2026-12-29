# The phases of Cloud Native Buildpacks as an ordinary build, so they need no access to the runtime or a registry.
FROM docker.io/paketobuildpacks/ubuntu-noble-builder:0.0.255 AS build
LABEL io.firekeeper.buildpacks=stage
USER root
RUN mkdir -p /layers /workspace /cnb/process && chown cnb:cnb /layers /workspace && ln -s /cnb/lifecycle/launcher /cnb/process/web
COPY --chown=1001:1001 . /workspace
RUN rm -f /workspace/.firekeeper.Dockerfile && mkdir -p /platform/env \
  && if [ -d /workspace/.firekeeper.platform ]; then cp /workspace/.firekeeper.platform/env/* /platform/env/ && rm -rf /workspace/.firekeeper.platform; fi
USER 1001:1001
ENV CNB_PLATFORM_API=0.14
RUN printf '[run-image]\n  reference = "docker.io/paketobuildpacks/ubuntu-noble-run:0.0.182"\n' > /layers/analyzed.toml \
  && { /cnb/lifecycle/detector -app /workspace -layers /layers -platform /platform \
    || { echo 'No buildpack knows this app. Add a Dockerfile, or see https://paketo.io/docs/ for the files that they look for.'; exit 1; }; }
RUN /cnb/lifecycle/builder -app /workspace -layers /layers -platform /platform
# The first process is the main one. Layers without "launch" are only for the build.
RUN metadata=/layers/config/metadata.toml \
  && { grep -q '^\[\[processes\]\]' $metadata || { echo 'The buildpacks found no start command. Add a file named Procfile with the line: web: COMMAND'; exit 1; }; } \
  && { grep -q '^  type = "web"$' $metadata || sed -i '0,/^  type = /s/^  type = .*/  type = "web"/' $metadata; } \
  && for layer in /layers/*/*/; do layer=${layer%/}; \
    [ -f "$layer.toml" ] && ! grep -Eq '^ *launch = true' "$layer.toml" && rm -rf "$layer" "$layer.toml"; done; \
  rm -rf /layers/sbom /layers/analyzed.toml /layers/plan.toml; true

FROM docker.io/paketobuildpacks/ubuntu-noble-run:0.0.182
COPY --from=build /cnb/lifecycle/launcher /cnb/lifecycle/launcher
COPY --from=build /cnb/process /cnb/process
COPY --from=build --chown=1001:1001 /layers /layers
COPY --from=build --chown=1001:1001 /workspace /workspace
ENV CNB_LAYERS_DIR=/layers CNB_APP_DIR=/workspace CNB_PLATFORM_API=0.14
WORKDIR /workspace
ENTRYPOINT ["/cnb/process/web"]
