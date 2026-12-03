FROM python:3.12-slim

ENV PYTHONDONTWRITEBYTECODE=1 \
    PYTHONUNBUFFERED=1
ENV DJANGO_SECRET_KEY=change-me-in-production

RUN apt-get update && apt-get install -y --no-install-recommends libpq5

WORKDIR /app
COPY . /app
RUN pip install --no-cache-dir -r requirements.txt

ADD config/gunicorn.conf.py /app/config/

EXPOSE 8000
CMD gunicorn app.wsgi:application --config config/gunicorn.conf.py
