# Bandwidth vs Page Speed

Инструменты для измерения скорости интернет-подключения и параметров полной
загрузки веб-страниц.

Основной сайт работы: `https://www.dfki.de/`. Домен начинается с `df`,
используется как стабильная европейская площадка для базовых измерений.

## Архитектура

- `scripts/measure_speed` измеряет downstream `C` загрузкой бинарного
  HTTPS-потока и пишет результаты в JSONL.
- `scripts/measure_page` запускает Google Chrome в headless-режиме,
  управляет им через Chrome DevTools Protocol, отключает кэш и измеряет
  размер `S`, время полной загрузки `T`, число сетевых запросов и число
  distinct origins.
- `scripts/analyze` считает средние значения, 95% доверительные
  интервалы, интервал Уэлча для `C - S/T`, параметры модели и ошибки на
  train/test-выборках.

Сырые данные и сводные результаты создаются в `artifacts/`. Эта директория не
предназначена для коммита.

## Требования

- Go 1.26+.
- Google Chrome.

На macOS путь к Chrome определяется автоматически. Если Chrome установлен в
нестандартном месте, передайте `-chrome /path/to/chrome` или задайте переменную
окружения `CHROME`.

## Быстрая проверка

```bash
GOCACHE="$PWD/artifacts/go-build" go run ./scripts/measure_speed -runs 1 -url 'https://speed.cloudflare.com/__down?bytes=1000000' -out /tmp/speed_smoke.jsonl
GOCACHE="$PWD/artifacts/go-build" go run ./scripts/measure_page -url https://www.wikipedia.org/ -runs 1 -out /tmp/page_smoke.jsonl
```

## Полный прогон

```bash
GOCACHE="$PWD/artifacts/go-build" go run ./scripts/measure_speed -runs 10 -url 'https://speed.cloudflare.com/__down?bytes=50000000' -out artifacts/raw/speed.jsonl
GOCACHE="$PWD/artifacts/go-build" go run ./scripts/measure_page -preset lab1 -target-runs 10 -model-runs 5 -out artifacts/raw/pages.jsonl
GOCACHE="$PWD/artifacts/go-build" go run ./scripts/analyze -speed artifacts/raw/speed.jsonl -pages artifacts/raw/pages.jsonl -out artifacts/processed/summary.json
```
