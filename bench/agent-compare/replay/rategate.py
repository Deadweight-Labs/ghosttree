"""Rate-Gate: bremst den Start von Sitzungen (Mindestabstand, Sitzungen je Minute) und kühlt nach Infrastrukturfehlern ab.
Uhr und Schlaf sind einsetzbar, damit Tests ohne Warten laufen. Thread-sicher: die Plätze werden unter einer Sperre vergeben."""
from __future__ import annotations

import threading
import time
from collections import deque


class RateGate:
    def __init__(self, min_interval=0.0, per_minute=None, cooldown=0.0, clock=time.monotonic, sleep=time.sleep):
        self.min_interval, self.per_minute, self.cooldown = min_interval, per_minute, cooldown
        self.clock, self.sleep = clock, sleep
        self._lock = threading.Lock()
        self._next = 0.0
        self._starts = deque()
        self.waited = 0.0

    def acquire(self):
        """Blockiert bis zum nächsten freien Platz und liefert die Wartezeit in Sekunden."""
        with self._lock:
            now = self.clock()
            slot = max(now, self._next)
            if self.per_minute and len(self._starts) >= self.per_minute:
                slot = max(slot, self._starts[-self.per_minute] + 60.0)
            self._next = slot + self.min_interval
            self._starts.append(slot)
            while len(self._starts) > (self.per_minute or 1):
                self._starts.popleft()
            wait = max(0.0, slot - now)
            self.waited += wait
        if wait:
            self.sleep(wait)
        return wait

    def report(self, infra):
        """Nach einer Sitzung: ein Infrastrukturfehler verschiebt den nächsten Platz um die Abkühlzeit."""
        if infra and self.cooldown:
            with self._lock:
                self._next = max(self._next, self.clock() + self.cooldown)


class NoGate:
    waited = 0.0

    def acquire(self):
        return 0.0

    def report(self, infra):
        pass
