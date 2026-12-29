# The projects of accuracy.py, each at one commit, with what their tests need.
FROM golang:1.27
ENV PATH=/root/.cargo/bin:/usr/local/go/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
RUN apt-get update && apt-get install -y python3-venv less zsh fish tmux && python3 -m venv /venv \
 && /venv/bin/pip install -q pytest pytest-timeout tree-sitter tree-sitter-go tree-sitter-rust
RUN curl -sSf https://sh.rustup.rs | sh -s -- -y --profile minimal
RUN git config --global advice.detachedHead false && git config --global init.defaultBranch main \
 && get() { mkdir -p /p/$1 && cd /p/$1 && git init -q && git fetch -q --depth 1 https://github.com/$2 $3 && git checkout -q FETCH_HEAD; } \
 && get fzf junegunn/fzf e6e84a68d7ef7eba3ac0befd17b3f55f8c063107 \
 && get gin gin-gonic/gin 9bc6427b1f7eea77cf553b41d83deef627d2380f \
 && get cobra spf13/cobra 75790e48fb73c8ba027e0163157a86ce8604ca3e \
 && get click pallets/click c69643b60cf971cd5d8e5d3902632807ceab9b8f \
 && get flask pallets/flask 49943b5a94413a530761350f04e896f76e8d620e \
 && get httpx encode/httpx 15e21e9ea3cad4f06e22a7e704aabefdf43d2e29 \
 && get ripgrep BurntSushi/ripgrep 4065a9e951fd820ef64818d77eb95de7163cbdf0 \
 && get fd sharkdp/fd b422e5d8c9cffaa1ae43ba68e7b97a60fb3e8ae5 \
 && get just casey/just 192be38435e45c0502bc860ee696038da77e176c
RUN for p in fzf gin cobra; do (cd /p/$p && go mod download); done; for p in ripgrep fd just; do (cd /p/$p && cargo fetch -q); done
# One environment each: they pin different versions.
RUN for p in click flask httpx; do cp -r /venv /venv-$p && python3 -m venv --upgrade /venv-$p; done \
 && /venv-click/bin/python -m pip install -q -e /p/click && /venv-flask/bin/python -m pip install -q -e /p/flask asgiref python-dotenv \
 && /venv-httpx/bin/python -m pip install -q -e "/p/httpx[brotli,cli,http2,socks,zstd]" chardet trio trustme uvicorn cryptography
COPY . /src
RUN cd /src && go build -o /usr/local/bin/needtest ./cmd/needtest
