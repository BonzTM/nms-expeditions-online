"""Start the program without the settings of OpenSSL in the environment.

The program has root or administrator rights. These variables could give it other trusted authorities, or load code.
OpenSSL reads some of them when the ssl module is imported, so they go first.
"""

import os

for name in ("SSL_CERT_FILE", "SSL_CERT_DIR", "OPENSSL_CONF", "OPENSSL_MODULES", "OPENSSL_ENGINES", "SSLKEYLOGFILE"):
    os.environ.pop(name, None)

from nms_expeditions_online.app import main  # noqa: E402

if __name__ == "__main__":
    main()
