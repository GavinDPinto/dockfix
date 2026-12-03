FROM ubuntu
MAINTAINER someone@example.com

ENV AWS_SECRET_ACCESS_KEY=not-a-real-key-but-still-bad
ARG DB_PASSWORD=hunter2
ARG NPM_TOKEN

RUN apt-get update
RUN apt-get install -y curl python3 python3-pip git
RUN curl -fsSL https://deb.nodesource.com/setup_20.x | bash -
RUN apt-get install -y nodejs

ADD . /app
WORKDIR /app
RUN npm install
RUN pip3 install -r requirements.txt
RUN cd frontend && npm run build

ADD https://example.com/tools/healthcheck.sh /usr/local/bin/healthcheck.sh
EXPOSE 80
CMD npm start
