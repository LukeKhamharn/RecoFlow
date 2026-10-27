FROM python:3.12-slim
WORKDIR /app
COPY ranker/requirements.txt ./
RUN pip install --no-cache-dir -r requirements.txt && useradd --uid 10001 --create-home reco
COPY ranker/*.py ./
USER 10001:10001
ENV RANK_ADDR=0.0.0.0:50051
CMD ["python", "server.py"]
