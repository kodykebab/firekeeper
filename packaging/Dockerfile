FROM scratch
ARG TARGETPLATFORM
COPY $TARGETPLATFORM/firekeeper-controller $TARGETPLATFORM/fk /usr/bin/
ENTRYPOINT ["/usr/bin/firekeeper-controller"]
