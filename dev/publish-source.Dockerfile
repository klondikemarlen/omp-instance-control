FROM ubuntu:26.04

RUN apt-get update --error-on=any \
    && apt-get install --yes --no-install-recommends \
        bash-completion \
        build-essential \
        debhelper \
        dpkg-dev \
        gcc \
        git \
        golang-github-jmespath-go-jmespath-dev \
        golang-go \
        gpg \
        gpgv \
        jq \
        libc6-dev \
        make \
        nodejs \
        python3 \
        xz-utils \
    && rm -rf /var/lib/apt/lists/*

COPY prepare-ubuntu-source.py /usr/local/libexec/prepare-ubuntu-source.py
