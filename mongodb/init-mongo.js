db = db.getSiblingDB('earthquake_db');

// Buat koleksi
db.createCollection('earthquakes');
db.createCollection('users');

// Indeks Geospasial 2dsphere
db.earthquakes.createIndex({ "location": "2dsphere" });
db.users.createIndex({ "last_known_location": "2dsphere" });

// Compound Index untuk filter & sorting historis
db.earthquakes.createIndex({ "datetime": 1, "magnitude": -1 });

// Unique Index utama berbasis event_id
db.earthquakes.createIndex({ "event_id": 1 }, { unique: true });