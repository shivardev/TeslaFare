from http.server import SimpleHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
import re

class Preview(SimpleHTTPRequestHandler):
    def __init__(self,*args,**kwargs):
        super().__init__(*args, directory=str(Path(__file__).parent/'dist'), **kwargs)

    def do_GET(self):
        if re.fullmatch(r'/trip/[0-9a-f-]{36}/?',self.path.split('?')[0]):
            self.path='/index.html'
        super().do_GET()

ThreadingHTTPServer(('127.0.0.1',8802),Preview).serve_forever()
