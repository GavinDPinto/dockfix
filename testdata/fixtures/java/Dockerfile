FROM maven:3.9-eclipse-temurin-21

ARG MAVEN_REPO_TOKEN
WORKDIR /app
COPY . .
RUN mvn -B package -DskipTests

ADD https://github.com/open-telemetry/opentelemetry-java-instrumentation/releases/download/v2.6.0/opentelemetry-javaagent.jar /otel/agent.jar

EXPOSE 8080
CMD ["java", "-javaagent:/otel/agent.jar", "-jar", "target/app.jar"]
