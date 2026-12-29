FROM docker.io/library/node:26-alpine@sha256:5f34ae846dc28d3666d2929d94301a3cf79ca946c36f467525ee869dfb171e33
WORKDIR /functions
ENV NODE_ENV=production
COPY .firekeeper/server.mjs package*.json ./
RUN rm server.mjs; if [ -f package-lock.json ]; then npm ci; elif [ -f package.json ]; then npm install; fi
COPY . .
RUN list=$(node .firekeeper/server.mjs --list) && echo "$list" | while read -r file; do node --check "$file" || exit 1; done
USER node
CMD ["node", "/functions/.firekeeper/server.mjs"]
