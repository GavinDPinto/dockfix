FROM node:20

RUN apt-get update
RUN apt-get install -y python3 make g++

WORKDIR /usr/src/app

# Copy the application
COPY . .
RUN npm ci && npm run build

ENV NODE_ENV=production
EXPOSE 3000
CMD ["node", "dist/server.js"]
