# The S7commPlus test server of s7commplus-python (MIT), for the interop suite.
# Built on the machine that runs the suite, and not published.
FROM python:3.13-slim@sha256:8ecf205d1da0963036b80808e1d91b2a92c6eb305ecf9e663b5b4934e33d0f1f
COPY requirements.txt /srv/
RUN pip install --no-cache-dir --disable-pip-version-check --only-binary=:all: --require-hashes -r /srv/requirements.txt
COPY serve.py /srv/
USER nobody
CMD ["python", "-u", "/srv/serve.py"]
